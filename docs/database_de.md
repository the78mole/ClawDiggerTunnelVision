# Datenbank

English version: [database.md](database.md)

Der Dienst merkt sich alles in einer SQLite-Datei, `coordinator.sqlite3` im Volume `data`.
Diese Seite zeigt ihre 23 Tabellen in Schema-Version 1 und wie sie zusammenhängen. Definiert
sind sie in [`internal/store/store.go`](../internal/store/store.go).

Nur der Container `service` erreicht die Datei. Die Webseite, die API und `broker` fragen den Dienst, jeder
über einen eigenen Socket.

## Überblick

Fast alles gehört zu einem Auftrag (`jobs`). Ein Auftrag ist ein Review für einen Stand eines
Pull Requests oder für ein ganzes Repository.

```mermaid
erDiagram
    direction LR
    repositories ||--o{ jobs : "repository"
    repositories ||--o| setups : "repository"
    repositories ||--o{ commands : "repository"
    repositories ||--o{ notes : "repository"
    repositories ||--o{ told : "repository"
    commands |o..o{ jobs : "comment"
    jobs ||--o{ answers : "job"
    jobs ||--o{ requests : "job"
    jobs ||--o{ batches : "job"
    jobs ||--o{ spending : "job"
    tokens |o..o{ batches : "payer"
    tokens |o..o{ spending : "payer"
    jobs ||--o| reviews : "job"
    reviews ||--o| posts : "job"
    jobs ||--o| checks : "job"
    commands |o..o{ posts : "comment"
    jobs ||--o| wholes : "job"
    jobs |o--o{ wholes : "continues"
    wholes ||--o{ parts : "job"
    tokens ||--o{ token_repositories : "token"
    repositories ||--o{ token_repositories : "repository"
    tokens |o..o{ actions : "token"
    jobs |o--o{ actions : "job"
    tokens |o..o{ jobs : "payer"
    signs
    accounts
    blocked
    texts
    windows
```

So liest du die Linien:

| Linie | Bedeutung |
| --- | --- |
| durchgezogen | Ein Fremdschlüssel. SQLite lehnt eine Zeile ab, deren Gegenstück es nicht gibt. |
| gepunktet | Nur die Werte passen zusammen, ohne Fremdschlüssel. Eine Zeile kann ohne Gegenstück existieren. |
| das Ende an einer Tabelle | `\|\|` genau eine, `o\|` oder `\|o` keine oder eine, `o{` beliebig viele |

Der Text an der Linie nennt die Spalte, die verknüpft. `repository` zeigt immer auf `repositories.id` und `job`
auf den Auftrag mit dieser `jobs.id`. `comment` steht für `commands.comment` im selben Repository, `payer` und
`token` stehen für `tokens.id`.

Im Diagramm fehlt, dass `notes` und `told` ihren Pull Request wie `jobs` mit `repository` und
`number` nennen. Eine Tabelle der Pull Requests gibt es nicht.

## Warteschlange und Befehle

```mermaid
erDiagram
    direction LR
    repositories ||--o{ jobs : "repository"
    repositories ||--o| setups : "repository"
    repositories ||--o{ commands : "repository"
    repositories ||--o{ notes : "repository"
    repositories ||--o{ told : "repository"
    commands |o..o{ jobs : "comment"
    repositories {
        INTEGER id PK
        TEXT platform
        INTEGER number
        TEXT name
        TEXT key "or NULL"
        INTEGER first_seen
        INTEGER looked
        TEXT comments_until
        INTEGER installed
        TEXT branch
        TEXT choice
        INTEGER ended
        INTEGER paused
        INTEGER anew
    }
    setups {
        INTEGER repository PK,FK
        TEXT data
    }
    jobs {
        INTEGER id PK
        INTEGER repository FK
        INTEGER number
        TEXT head
        TEXT target
        TEXT title
        TEXT body
        INTEGER requested
        INTEGER force
        INTEGER deep
        TEXT author_group
        INTEGER comment
        TEXT payer
        TEXT way
        TEXT state
        TEXT reason
        INTEGER created
        INTEGER queued
        INTEGER ready
        INTEGER lease
        INTEGER lease_until
        INTEGER crashes
        INTEGER attempts
        INTEGER estimate
        TEXT model
        TEXT marker
        INTEGER batched
        TEXT progress
        TEXT base
        TEXT unread "or NULL"
    }
    commands {
        INTEGER repository PK,FK
        INTEGER comment PK
        INTEGER at
        TEXT command
        TEXT author
    }
    notes {
        INTEGER id PK
        INTEGER repository FK
        INTEGER number
        TEXT text
        INTEGER ready
        INTEGER attempts
    }
    told {
        INTEGER repository PK,FK
        INTEGER number PK
        TEXT text PK
    }
```

- **`repositories`**: die Repositories, die der Dienst kennt. `number` ist die Nummer auf GitHub und ändert sich nie. Darum bleibt
  alles bei einem Repository, das einen neuen Namen bekommt. `platform` ist die Adresse, etwa `https://github.com`.
  - `name` ist der jetzige Name, `key` derselbe in Kleinbuchstaben. `key` ist NULL, wenn ein anderes Repository den Namen übernommen hat.
  - `looked` ist 1, sobald die beim Start offenen Pull Requests ausgelassen sind. Bis zum Zeitpunkt `comments_until` sind
    die Kommentare gelesen. `installed` ist 1, wenn die GitHub App Zugriff hat, und `branch` ist der Standard-Branch.
  - `choice` ist, was jemand auf der Webseite gewählt hat: `publish`, `quiet` (aktiv, aber auf GitHub wird nichts geschrieben) oder leer.
    `ended` ist der Zeitpunkt der Deaktivierung, `paused` der Beginn der Pause, und `anew` ist 1 von der Aktivierung, bis der
    Dienst dort nachgesehen hat.
- **`setups`**: was über die Einstellungsdatei eines Repositorys bekannt ist, als JSON, zum Beispiel ihre unbekannten Einträge.
- **`jobs`**: die Warteschlange und was aus jedem Auftrag wurde.
  - `number` ist der Pull Request, 0 ein Review des ganzen Repositorys. `head` ist der geprüfte
    Commit, `target` der damals neueste Commit des Ziel-Branches. `base` ist der Commit, ab dem das Review die Änderung
    gesehen hat, und `unread` eine JSON-Liste der geänderten Dateien, die es ausgelassen hat. Eine Freigabe braucht beides.
  - `requested` ist 1, wenn ein Mensch oder ein Programm das Review verlangt hat, `force`, wenn es über die weichen Limits
    hinausgeht, `deep`, wenn es das bessere Modell nutzt. `comment` ist der Kommentar mit dem Befehl oder 0.
  - `payer` ist das Token, dessen Budget zahlt, sonst leer, und `way` ist dann `api` oder `mcp`.
  - `state` hat einen der Werte unten, `reason` begründet ihn. `queued` ist der Platz in der Warteschlange, `ready` der früheste Start.
  - `lease` zählt hoch, wenn ein Arbeiter den Auftrag nimmt, und `lease_until` ist, wie lange er still sein darf. Danach übernimmt
    ein anderer. `crashes` zählt, wie oft das passiert ist, `attempts` die Fehler hintereinander.
  - `estimate` ist, was in den Limits für das Review reserviert ist. `model`, `marker` und `batched` bleiben bis zu seinem Ende
    gleich: `marker` ist ein zufälliger Text, der fremden Text in den Prompts abgrenzt, und `batched` der Beginn mit der Batch API oder 0.
  - `progress` enthält die Schritte und Befunde, die der Check auf GitHub zeigt, als JSON.
- **`commands`**: Kommentare, deren Befehl erledigt ist, damit keiner doppelt ausgeführt wird. `comment` ist
  die ID des Kommentars auf GitHub. `command` und `author` sind leer, wenn der Befehl abgelehnt wurde.
- **`notes`**: kurze Antworten, die noch in einen Pull Request geschrieben werden. Danach werden sie gelöscht.
- **`told`**: welche Hinweise auf ein Limit ein Pull Request seit seinem letzten Review schon bekommen
  hat, damit sich keiner wiederholt.

Der eindeutige Index `one_job_per_commit` erlaubt je `repository`, `number` und `head` nur einen Auftrag.
Ausgenommen sind Aufträge, die jemand verlangt hat (`requested = 1`).

| `jobs.state` | Bedeutung |
| --- | --- |
| `before` | Der Pull Request war schon offen, als der Dienst das Repository zum ersten Mal sah. Er wird nicht von selbst geprüft. |
| `offered` | Review eines ganzen Repositorys, das noch niemand bestätigt hat |
| `waiting` | Wartet auf den Start, auf den nächsten Versuch, auf ein Limit oder auf die Batch API, siehe `reason` |
| `running` | Wird gerade geprüft |
| `done` | Fertig, das Ergebnis steht in `reviews` |
| `skipped`, `refused` | Nicht geprüft, siehe `reason` |
| `superseded` | Ein neuerer Auftrag hat ihn ersetzt |
| `failed` | Mit einem Fehler beendet, siehe `reason` |

## Laufende Reviews und Kosten

```mermaid
erDiagram
    direction LR
    jobs ||--o{ answers : "job"
    jobs ||--o{ requests : "job"
    jobs ||--o{ batches : "job"
    jobs ||--o{ spending : "job"
    tokens |o..o{ batches : "payer"
    tokens |o..o{ spending : "payer"
    answers {
        INTEGER job PK,FK
        INTEGER part PK
        INTEGER step PK
        BLOB data
    }
    requests {
        INTEGER job PK,FK
        INTEGER lease PK
        INTEGER at
        INTEGER most
    }
    batches {
        TEXT batch PK
        INTEGER job FK
        TEXT model
        TEXT payer
        INTEGER most
        INTEGER taken_back
    }
    spending {
        INTEGER at
        INTEGER job FK
        TEXT model
        TEXT payer
        INTEGER cost
        INTEGER input
        INTEGER output
    }
    windows {
        TEXT name PK
        INTEGER began
        INTEGER used
    }
    jobs {
        INTEGER id PK
    }
    tokens {
        TEXT id PK
    }
```

- **`answers`**: was das Modell geantwortet hat, eine Zeile je Schritt. Nach einem Neustart geht ein Review dort
  weiter. `part` ist 0 für das Review selbst, 1 für den Guide, 2 für Übersetzungen und bei einem ganzen Repository
  die Nummer des Teils plus 10. Die Antworten werden gelöscht, wenn der Teil oder das Review fertig ist.
- **`requests`**: laufende Anfragen an das Modell, und was jede höchstens kostet (`most`). Das zählt für die harten
  Limits, bis die Antwort da ist.
- **`batches`**: dasselbe für Batches, deren Kosten noch nicht bekannt sind. `taken_back` ist 1, wenn niemand die Antwort mehr
  braucht. Hat das Modell schon geantwortet, kostet sie trotzdem Geld und wird gezählt.
- **`spending`**: eine Zeile je Aufruf des Modells, mit Tokens und Kosten. Daraus kommen die Limits und die
  Kosten auf der Webseite. `payer` ist das Token, gegen dessen Budget die Kosten zählen, sonst leer.
- **`windows`**: die jetzigen Fenster von 5 Stunden und einer Woche, mit ihrem Beginn und dem, was darin ausgegeben wurde. Ein Fenster
  beginnt mit der ersten Anfrage, nachdem das vorige geendet hat.

## Ergebnisse und Schreiben auf GitHub

```mermaid
erDiagram
    direction LR
    jobs ||--o| reviews : "job"
    reviews ||--o| posts : "job"
    jobs ||--o| checks : "job"
    commands |o..o{ posts : "comment"
    reviews {
        INTEGER job PK,FK
        INTEGER findings
        TEXT model
        INTEGER lines
        INTEGER at
        BLOB data
        TEXT text
        TEXT settings
    }
    posts {
        INTEGER job PK,FK
        TEXT state
        TEXT reason
        INTEGER ready
        INTEGER attempts
        TEXT guide
        INTEGER new_guide
        INTEGER guide_lease
        INTEGER guide_until
        INTEGER comment
        TEXT verdict
        INTEGER pending
        TEXT conversations "or NULL"
    }
    checks {
        INTEGER job PK,FK
        INTEGER run
        TEXT shown
    }
    jobs {
        INTEGER id PK
    }
    commands {
        INTEGER comment PK
    }
```

- **`reviews`**: das fertige Review. `data` enthält die Befunde als JSON, `text` das Review zum Lesen, und `findings` ist ihre
  Zahl. `settings` ist, was die Texte auf GitHub von den damaligen Einstellungen brauchen, als JSON, etwa die Sprache.
- **`posts`**: Reviews, die auf GitHub geschrieben werden, in den Pull Request oder beim ganzen
  Repository in ein Issue und den Entwurf eines Advisorys. `state` ist `waiting`, `done`,
  `superseded`, `failed` oder `skipped` (der Dienst schreibt nicht in das Repository).
  - `guide` ist, was das Modell über die Änderung sagt, als JSON. Leer heißt, dass es nicht gefragt wurde, und `null`, dass es
    nicht geantwortet hat. `new_guide` ist 1, solange es noch einen schreiben muss. `guide_lease` und `guide_until` sind dafür,
    was `lease` und `lease_until` für einen Auftrag sind.
  - `comment` ist der Kommentar mit dem Befehl, neu zu schreiben, oder 0. `verdict` und `pending` sind das Ergebnis und die Zahl der
    offenen Befunde. `conversations` hält als JSON fest, welche Unterhaltungen geschlossen sind, oder ist NULL, wenn das nicht bekannt ist.
- **`checks`**: der Eintrag unter den Checks eines Commits. `run` ist seine ID auf GitHub oder 0, wenn GitHub
  ihn abgelehnt hat. `shown` ist, was dort gerade steht, als JSON.

## Ganze Repositories

```mermaid
erDiagram
    direction LR
    jobs ||--o| wholes : "job"
    jobs |o--o{ wholes : "continues"
    wholes ||--o{ parts : "job"
    wholes {
        INTEGER job PK,FK
        TEXT left_out
        TEXT mark
        INTEGER batch
        INTEGER finish_by
        TEXT ended
        INTEGER continues FK "or NULL"
        INTEGER issue
        TEXT advisory
        TEXT refused
    }
    parts {
        INTEGER job PK,FK
        INTEGER number PK
        INTEGER lines
        TEXT files
        TEXT state
        INTEGER estimate
        INTEGER ready
        INTEGER attempts
        INTEGER price
        BLOB data "or NULL"
    }
    jobs {
        INTEGER id PK
    }
```

- **`wholes`**: eine Zeile für jedes Review eines ganzen Repositorys, dessen Dateien gezählt sind. `left_out` nennt die Dateien, die zu
  groß sind. `issue` ist das Issue mit den Befunden, `advisory` die Adresse des Entwurfs mit den
  vertraulichen, und `refused` sagt, warum es keinen gibt. Über `mark` findet der Dienst beide auf GitHub
  wieder. `ended` ist der Grund, falls das Review vorzeitig aufhörte. `batch` ist 1, wenn es die
  Batch API nutzt, `finish_by` der Zeitpunkt, bis zu dem es fertig sein soll, oder 0.
  `continues` ist der Auftrag, dessen Review vorzeitig endete, wenn dieses nur die übrigen Teile enthält,
  oder NULL.
- **`parts`**: die Teile, in denen das Repository geprüft wird. `state` ist `open`, `begun`, `done` oder `left` (dieser Auftrag prüft
  ihn nicht mehr). `data` ist das fertige Review eines Teils und bis dahin NULL. `estimate` sind die erwarteten Kosten, `price`
  die tatsächlichen, als gäbe es keine Batches. `ready` und `attempts` gehören zum nächsten Versuch nach einem Fehler.

## Token

```mermaid
erDiagram
    direction LR
    tokens ||--o{ token_repositories : "token"
    repositories ||--o{ token_repositories : "repository"
    tokens |o..o{ actions : "token"
    jobs |o--o{ actions : "job"
    tokens |o..o{ jobs : "payer"
    tokens {
        TEXT id PK
        BLOB hash
        TEXT name
        TEXT creator
        INTEGER creator_number
        INTEGER created
        INTEGER until
        TEXT api
        TEXT mcp
        INTEGER security
        INTEGER everywhere
        INTEGER budget
    }
    token_repositories {
        TEXT token PK,FK
        INTEGER repository PK,FK
    }
    actions {
        TEXT id PK
        TEXT token
        TEXT way
        TEXT name
        INTEGER at
        TEXT state
        TEXT answer
        INTEGER job FK "or NULL"
    }
    jobs {
        INTEGER id PK
    }
    repositories {
        INTEGER id PK
    }
```

- **`tokens`**: die Token für die API und den MCP-Server. `hash` ist der SHA-256 des Tokens, aus dem es niemand zurücklesen kann. `creator` und
  `creator_number` sind die Person, die es angelegt hat, mit der Nummer ihres Kontos auf GitHub oder 0 beim Passwort. `until` ist das
  Ende. `api` und `mcp` sind `none`, `read` oder `write`. `security` ist 1, wenn es Befunde lesen darf, die Sicherheitslücken sein könnten,
  `everywhere`, wenn es alle Repositories sehen darf, und `budget` ist der Betrag je Monat.
- **`token_repositories`**: die Repositories, die ein Token sehen darf, wenn es nicht für alle gilt. Sie werden mit dem Token gelöscht.
- **`actions`**: was Programme über die API oder den MCP-Server verlangt haben, und was daraus geworden ist. Das Programm kennt
  `id`. `way` ist `api` oder `mcp`, `name` das, was es wollte, etwa `pause`. `state` ist `running`, `done`, `refused` oder `failed`, `answer` erklärt
  ihn, und `job` ist der Auftrag, um den es geht, oder NULL. Eine Zeile bleibt, auch wenn ihr Token gesperrt wird.

## Tabellen ohne Verknüpfung

```mermaid
erDiagram
    direction LR
    accounts {
        TEXT name PK
        INTEGER number
    }
    blocked {
        TEXT name PK
        INTEGER number PK
    }
    signs {
        TEXT name PK
        INTEGER at
    }
    texts {
        TEXT language PK
        TEXT text PK
        TEXT translation
    }
```

- **`accounts`**: zu jedem Namen in den Einstellungen die Nummer des GitHub-Kontos, das ihn hier zuerst benutzt hat. Niemand anders kann
  den Namen später benutzen, siehe [Anmeldung auf der Webseite](installation_de.md#anmeldung-auf-der-webseite).
- **`blocked`**: die Nummern der Konten, die einen Namen aus `people.block` benutzt haben. Sie bleiben auch unter einem anderen Namen gesperrt.
- **`signs`**: wann der Dienst zuletzt auf GitHub gesehen hat (`poll`), und wann er die Daten einer früheren Version übernommen hat.
- **`texts`**: Übersetzungen der festen Texte in Sprachen, die nicht zum Programm gehören.

## Gut zu wissen

- **Typen:** Alle Tabellen sind `STRICT`, SQLite erzwingt also die Typen. Zeiten sind Millisekunden seit 1970 (UTC),
  nur `comments_until` ist ein Text, wie GitHub ihn schreibt. Geld steht in Millionsteln eines Dollars. Ja und Nein sind 1 und 0. Wo eine
  Zahl oder eine Zeit fehlt, steht 0.
- **Nicht in der Datenbank:** Wer auf der Webseite angemeldet ist, steht nur im Speicher des Containers `web`. Die Kopien der Repositories
  liegen im Volume `mirrors`, die Listen bekannter Lücken in `lists`.
- **Updates:** `PRAGMA user_version` enthält die Schema-Version. Beim Start ergänzt der Dienst fehlende
  Schritte selbst. Eine ältere Version lehnt eine neuere Datenbank ab, mach vor einem Update also ein
  [Backup](installation_de.md#gut-zu-wissen).
- **Die Datei `clawdigger.sqlite3`** daneben stammt von einer früheren Version, siehe
  [Update von einer früheren Version](installation_de.md#update-von-einer-früheren-version).
- **Änderungen am Schema:** Hänge einen Eintrag an `schemas` an und ändere nie einen alten. Passe danach diese
  Seite und die englische Fassung an. `internal/store/docs_test.go` schlägt fehl, wenn die Diagramme nicht zur
  Datenbank passen.
