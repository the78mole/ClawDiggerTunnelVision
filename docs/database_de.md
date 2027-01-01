# Datenbank

English version: [database.md](database.md)

Der Dienst merkt sich alles in einer SQLite-Datei, `clawdigger.sqlite3` im Volume `data`.
Diese Seite zeigt ihre 18 Tabellen in Schema-Version 15 und wie sie zusammenhängen. Definiert
sind sie in [`clawdigger/store.py`](../clawdigger/store.py).

## Überblick

Fast alles gehört zu einem Auftrag (`jobs`). Ein Auftrag ist ein Review für einen Stand eines
Pull Requests oder für ein ganzes Repository.

```mermaid
erDiagram
    direction LR
    repositories |o..o{ jobs : "repository"
    repositories |o..o{ commands : "repository"
    repositories |o..o{ notes : "repository"
    repositories |o..o{ told : "repository"
    commands |o..o{ jobs : "comment"
    jobs |o..o{ actions : "job"
    commands |o..o{ posts : "comment"
    commands |o..o{ spending : "comment"
    jobs ||--o{ answers : "job"
    jobs ||--o{ conversations : "job"
    jobs ||--o| progress : "job"
    jobs ||--o{ cancelled_batches : "job"
    jobs ||--o{ spending : "job"
    jobs ||--o| reviews : "job"
    jobs ||--o| posts : "job"
    jobs ||--o| checks : "job"
    jobs ||--o| whole_reviews : "job"
    jobs ||--o{ whole_reviews : "continues"
    jobs ||--o{ parts : "job"
    signs_of_life
    texts
```

So liest du die Linien:

| Linie | Bedeutung |
| --- | --- |
| durchgezogen | Ein Fremdschlüssel. SQLite lehnt eine Zeile ohne ihren Auftrag ab. |
| gepunktet | Nur die Werte passen zusammen, ohne Fremdschlüssel. Eine Zeile kann ohne Gegenstück existieren. |
| das Ende an einer Tabelle | `\|\|` genau eine, `o\|` keine oder eine, `o{` beliebig viele |

Der Text an der Linie nennt die Spalte, die verknüpft. `job` zeigt immer auf `jobs.id`,
`repository` auf `repositories.name` und `comment` auf `commands.comment`.

Im Diagramm fehlt, dass `notes` und `told` ihren Pull Request wie `jobs` mit `repository` und
`number` nennen. Eine Tabelle der Pull Requests gibt es nicht.

## Warteschlange und Befehle

```mermaid
erDiagram
    direction LR
    repositories |o..o{ jobs : "repository"
    repositories |o..o{ commands : "repository"
    repositories |o..o{ notes : "repository"
    repositories |o..o{ told : "repository"
    commands |o..o{ jobs : "comment"
    jobs |o..o{ actions : "job"
    repositories {
        TEXT name PK
        REAL first_seen
        TEXT comments_until
    }
    jobs {
        INTEGER id PK
        TEXT repository
        INTEGER number
        TEXT head
        TEXT target
        TEXT title
        TEXT description
        INTEGER requested
        INTEGER force
        TEXT state
        TEXT reason
        REAL created
        REAL ready_at
        INTEGER attempts
        TEXT model
        TEXT author_group
        TEXT marker
        REAL estimate
        REAL batch_since "or NULL"
        INTEGER deep
        INTEGER comment "or NULL"
        TEXT base
        TEXT unread "or NULL"
        TEXT token
    }
    commands {
        INTEGER comment PK
        TEXT repository
        REAL at
        TEXT command
        TEXT author
    }
    notes {
        INTEGER id PK
        TEXT repository
        INTEGER number
        TEXT text
        REAL ready_at
        INTEGER attempts
    }
    told {
        TEXT repository PK
        INTEGER number PK
        TEXT kind PK
    }
    actions {
        INTEGER number PK
        TEXT id
        TEXT token
        TEXT way
        REAL at
        TEXT state
        TEXT answer
        INTEGER job "or NULL"
    }
```

- **`repositories`**: die Repositories, die der Dienst kennt. Bis zum Zeitpunkt `comments_until` sind
  ihre Kommentare gelesen.
- **`jobs`**: die Warteschlange und was aus jedem Auftrag wurde.
  - `number` ist der Pull Request, 0 ein Review des ganzen Repositorys. `head` ist der geprüfte
    Commit, `target` der damals neueste Commit des Ziel-Branches. `base` sagt, wo die Änderung beginnt,
    aber nur, wenn seit dem letzten Review keine einzige Datei neu war. Dann gilt es auch für `head`.
    `unread` ist eine JSON-Liste der geänderten Dateien, die das Review wegen `ignore` ausgelassen hat.
  - `requested` ist 1, wenn ein Mensch das Review verlangt hat, `force`, wenn es über die Limits
    hinausgeht, `deep`, wenn es das bessere Modell nutzt. `comment` ist der Kommentar mit dem Befehl, falls
    es einen gab.
  - `state` hat einen der Werte unten, `reason` begründet ihn. `ready_at` ist der früheste Start.
  - `marker` ist ein zufälliger Text, der fremden Text in den Prompts abgrenzt. `batch_since` ist gesetzt,
    wenn das Review die Batch API nutzt.
  `token` ist die Nummer des Tokens, dessen Budget zahlt, sonst leer.
- **`commands`**: Kommentare, deren Befehl erledigt ist, damit keiner doppelt ausgeführt wird. `comment` ist
  die ID des Kommentars auf GitHub, bei einem auf der Webseite gestarteten Review die negative ID des
  Auftrags. `command` und `author` sind leer, wenn der Befehl abgelehnt wurde oder
  älter als diese Spalten ist.
- **`notes`**: kurze Antworten, die noch in einen Pull Request geschrieben werden. Danach werden sie gelöscht.
- **`actions`**: was Programme über die API oder den MCP-Server verlangt haben, und was daraus geworden ist. `id` kennt
  das Programm, `token` ist die Nummer seines Tokens, `way` ist `api` oder `mcp`, `job` der Auftrag, um den es geht. Für ein Review, das so startet, steht
  in `commands` eine negative Zahl aus `number`, kleiner als alle von der Webseite.
- **`told`**: welche Hinweise auf ein Limit ein Pull Request seit seinem letzten Review schon bekommen
  hat, damit sich keiner wiederholt.

Der eindeutige Index `one_job_per_commit` erlaubt je `repository`, `number` und `head` nur einen Auftrag.
Ausgenommen sind Aufträge, die ein Mensch verlangt hat (`requested = 1`).

| `jobs.state` | Bedeutung |
| --- | --- |
| `before` | Der Pull Request war schon offen, als der Dienst das Repository zum ersten Mal sah. Er wird nicht von selbst geprüft. |
| `offered` | Review eines ganzen Repositorys, das noch niemand bestätigt hat |
| `waiting` | Wartet auf den Start oder den nächsten Versuch |
| `running` | Wird gerade geprüft |
| `batch` | Wartet auf die Batch API |
| `done` | Fertig, das Ergebnis steht in `reviews` |
| `skipped`, `refused` | Nicht geprüft, siehe `reason` |
| `superseded` | Ein neuerer Auftrag hat ihn ersetzt |
| `failed` | Mit einem Fehler beendet, siehe `reason` |

## Reviews und Kosten

```mermaid
erDiagram
    direction LR
    jobs ||--o{ answers : "job"
    jobs ||--o{ conversations : "job"
    jobs ||--o| progress : "job"
    jobs ||--o{ cancelled_batches : "job"
    jobs ||--o| reviews : "job"
    jobs ||--o{ spending : "job"
    commands |o..o{ spending : "comment"
    answers {
        INTEGER job PK,FK
        INTEGER part PK
        INTEGER step PK
        TEXT data
        TEXT usage
    }
    conversations {
        INTEGER job PK,FK
        INTEGER part PK
        TEXT data
    }
    progress {
        INTEGER job PK,FK
        TEXT data
    }
    cancelled_batches {
        TEXT id PK
        INTEGER job FK
    }
    reviews {
        INTEGER job PK,FK
        REAL at
        TEXT model
        INTEGER lines
        REAL dollars
        TEXT data
        TEXT text
    }
    spending {
        REAL at
        INTEGER job FK
        TEXT model
        INTEGER input
        INTEGER output
        INTEGER cache_write
        INTEGER cache_read
        REAL dollars
        INTEGER comment "or NULL"
        TEXT token
    }
    jobs {
        INTEGER id PK
    }
    commands {
        INTEGER comment PK
    }
```

- **`answers`**: fertige Schritte eines laufenden Reviews. Nach einem Neustart geht es dort
  weiter. Ist das Review fertig, werden sie gelöscht. `part` ist der Teil eines ganzen Repositorys,
  der auf die Batch API wartet, und sonst 0.
- **`conversations`**: der unfertige Schritt eines Reviews oder eines solchen Teils, als JSON.
- **`progress`**: die Schritte und Befunde, die der Check auf GitHub zeigt, als JSON.
- **`cancelled_batches`**: zurückgenommene Batches. Hat das Modell schon geantwortet, kostet die Antwort
  trotzdem Geld und wird gezählt.
- **`reviews`**: das fertige Review. `data` enthält die Befunde als JSON, `text` das Review zum Lesen.
- **`spending`**: eine Zeile je Aufruf des Modells, mit Tokens und Dollar. Daraus kommen die Limits und die
  Kosten auf der Webseite. `comment` ist der Befehl, für den die Kosten zählen, oder NULL ohne Befehl. `token`
  ist das Token, gegen dessen Budget die Kosten zählen, sonst leer.

## Schreiben auf GitHub

```mermaid
erDiagram
    direction LR
    jobs ||--o| posts : "job"
    jobs ||--o| checks : "job"
    commands |o..o{ posts : "comment"
    posts {
        INTEGER job PK,FK
        TEXT state
        TEXT reason
        REAL ready_at
        INTEGER attempts
        TEXT guide "or NULL"
        TEXT verdict
        INTEGER pending
        INTEGER comment "or NULL"
        TEXT conversations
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

- **`posts`**: Reviews, die auf GitHub geschrieben werden, in den Pull Request oder beim ganzen
  Repository in ein Issue und den Entwurf eines Advisorys. `state` ist `waiting`, `done`,
  `superseded`, `failed` oder `off` (das Repository steht nicht in der Einstellung `publish`). `guide` ist,
  was das Modell über die Änderung sagt, `verdict` und `pending` sind das Ergebnis und die Zahl der offenen
  Befunde. `conversations` hält als JSON fest, welche Unterhaltungen geschlossen sind. Mit der
  gleichnamigen Tabelle hat das nichts zu tun.
- **`checks`**: der Eintrag unter den Checks eines Commits. `run` ist seine ID auf GitHub oder 0, wenn GitHub
  ihn abgelehnt hat. `shown` ist, was dort gerade steht, als JSON.

## Ganze Repositories

```mermaid
erDiagram
    direction LR
    jobs ||--o| whole_reviews : "job"
    jobs ||--o{ whole_reviews : "continues"
    jobs ||--o{ parts : "job"
    whole_reviews {
        INTEGER job PK,FK
        TEXT left_out
        INTEGER issue
        TEXT advisory
        TEXT refused
        TEXT mark
        TEXT ended
        INTEGER batch
        REAL finish_by "or NULL"
        INTEGER continues FK "or NULL"
    }
    parts {
        INTEGER job PK,FK
        INTEGER number PK
        INTEGER lines
        TEXT files
        INTEGER skipped
        TEXT data "or NULL"
        INTEGER begun
        REAL ready_at
        INTEGER attempts
    }
    jobs {
        INTEGER id PK
    }
```

- **`whole_reviews`**: eine Zeile für jedes angebotene Review eines ganzen Repositorys. Ein Auftrag
  mit `number = 0` hat keine, wenn er vorher gescheitert ist. `left_out` nennt die Dateien, die zu
  groß sind. `issue` ist das Issue mit den Befunden, `advisory` die Adresse des Entwurfs mit den
  vertraulichen, und `refused` sagt, warum es keinen gibt. Über `mark` findet der Dienst beide auf GitHub
  wieder. `ended` ist der Grund, falls das Review vorzeitig aufhörte. `batch` ist 1, wenn es die
  Batch API nutzt, `finish_by` der Zeitpunkt, bis zu dem es fertig sein soll, oder NULL.
  `continues` ist der Job, dessen Review vorzeitig endete, wenn dieses nur die übrigen Teile enthält,
  oder NULL.
- **`parts`**: die Teile, in denen das Repository geprüft wird. `data` ist das fertige Review eines Teils und
  bis dahin NULL. Mit der Batch API werden mehrere Teile gleichzeitig geprüft: `begun` markiert sie,
  `ready_at` und `attempts` gehören zum nächsten Versuch nach einem Fehler.

## Tabellen ohne Verknüpfung

```mermaid
erDiagram
    direction LR
    signs_of_life {
        TEXT name PK
        REAL at
    }
    texts {
        TEXT language PK
        TEXT text PK
        TEXT translation
    }
```

- **`signs_of_life`**: wann der Dienst zuletzt auf GitHub (`poll`) und in seine Warteschlange (`work`)
  gesehen hat.
- **`texts`**: Übersetzungen der festen Texte in Sprachen, die nicht zum Programm gehören.

## Gut zu wissen

- **Typen:** Alle Tabellen sind `STRICT`, SQLite erzwingt also die Typen. Zeiten sind Sekunden seit 1970 (UTC),
  nur `comments_until` ist ein Text, wie GitHub ihn schreibt. Ja und Nein sind 1 und 0.
- **Nicht in der Datenbank:** Pausierte Repositories und noch offene Aufträge von der Webseite sind kleine
  Dateien in einem eigenen Ordner, denn die Webseite darf die Datenbank nur lesen.
- **Updates:** `PRAGMA user_version` enthält die Schema-Version. Beim Start ergänzt der Dienst fehlende
  Schritte selbst. Eine ältere Version lehnt eine neuere Datenbank ab, mach vor einem Update also ein
  [Backup](installation_de.md#gut-zu-wissen).
- **Änderungen am Schema:** Hänge einen Eintrag an `_SCHEMAS` an und ändere nie einen alten. Passe danach diese
  Seite und die englische Fassung an. `tests/test_database_docs.py` schlägt fehl, wenn die Diagramme nicht zur
  Datenbank passen.
