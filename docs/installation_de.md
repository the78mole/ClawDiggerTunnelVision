# Installation

English version: [installation.md](installation.md)

ClawDigger läuft mit Docker Compose auf arm64 und amd64. Du brauchst einen Rechner,
der immer an ist, eine eigene GitHub App und einen API-Schlüssel von Anthropic. Ein
offener Port ist nicht nötig: Der Dienst fragt GitHub einmal pro Minute. Mit
[Webhooks](#webhooks) geht es auf Wunsch schneller.

> Zunächst legt der Dienst seine Ergebnisse nur in der eigenen Datenbank ab. In Pull
> Requests schreibt er, sobald du die Repositories nennst, siehe
> [In Pull Requests schreiben](#in-pull-requests-schreiben).

## Aus dem Quelltext

Für einen Branch ohne veröffentlichte Images, etwa zum Ausprobieren: Das baut die Images, legt die GitHub App
mit den richtigen Rechten an, fragt nach dem API-Schlüssel und startet alles. Du brauchst nur Docker mit
Compose und einen Browser auf demselben Rechner. [So funktioniert es](how-it-works_de.md) erklärt die Schritte
und warum ClawDigger welches Recht braucht.

```sh
git clone --branch BRANCH https://github.com/OWNER/ClawDiggerTunnelVision && cd ClawDiggerTunnelVision
deploy/install.sh          # nach einer Änderung noch einmal, baut und startet neu
deploy/install.sh keys     # einen anderen API-Schlüssel für Claude eingeben
deploy/install.sh app      # die GitHub App neu anlegen oder eine andere nehmen
deploy/install.sh limits   # die Limits für die Kosten ändern
deploy/install.sh accounts # auch für andere Konten arbeiten, etwa eine Organisation
deploy/install.sh check    # Schlüssel und Repositories prüfen, kostet nichts
```

Der Rest dieser Anleitung gilt für die veröffentlichten Images. Läuft ClawDigger hier schon, siehe
[Update von einer früheren Version](#update-von-einer-früheren-version).

## 1. GitHub App anlegen

Wer ClawDigger betreibt, legt eine eigene App an. Sie braucht keinen Server und keine
Web-Adresse.

1. [New GitHub App](https://github.com/settings/apps/new) öffnen. Bei einer
   Organisation: *Settings*, *Developer settings*, *GitHub Apps*, *New GitHub App*.
2. Name: ein beliebiger freier Name, zum Beispiel `clawdigger-deinname`. Homepage URL:
   eine beliebige Adresse, zum Beispiel die deines Repositorys.
3. Webhook: den Haken bei *Active* entfernen. [Webhooks](#webhooks) kannst du später einschalten.
4. *Repository permissions*, sonst nichts:

   | Recht | Zugriff |
   | --- | --- |
   | Contents | Read-only (Read and write nur, um [Unterhaltungen zu schließen](#nach-einem-push) und eine [Einstellungsdatei vorzuschlagen](#repositories-aktivieren)) |
   | Pull requests | Read and write (Read-only reicht, solange nichts gepostet wird) |
   | Issues | Read and write (freiwillig, für das Ergebnis eines [ganzen Repositorys](#review-eines-ganzen-repositorys) und für das 👀 an [Befehlen](#befehle-im-pull-request), falls GitHub es sonst ablehnt) |
   | Checks | Read and write (freiwillig, zeigt den [Zustand eines Reviews](#zustand-bei-den-checks), auch nötig für die [Freigabe](#pull-requests-freigeben)) |
   | Commit statuses | Read-only (freiwillig, nur für die [Freigabe](#pull-requests-freigeben) in privaten Repositorys) |
   | Repository security advisories | Read and write (freiwillig, für mögliche Sicherheitslücken in einem [ganzen Repository](#review-eines-ganzen-repositorys)) |
   | Metadata | Read-only (setzt GitHub selbst) |

5. *Where can this GitHub App be installed?*: *Only on this account*, oder *Any account* für [mehrere Konten](#mehrere-konten).
6. *Create GitHub App*. Auf der nächsten Seite die *App ID* notieren.
7. *Credentials*, *Key pairs*, *New key*. Der Browser speichert eine `.pem`-Datei. Ohne
   diesen Schlüssel lässt GitHub die App nicht installieren.
8. Links *Install App*, dein Konto wählen, dann *Only select repositories* und die
   Repositorys, die geprüft werden sollen.

## 2. Dateien vorbereiten

```sh
mkdir -p clawdigger/secrets && cd clawdigger
url=https://raw.githubusercontent.com/the78mole/ClawDiggerTunnelVision/main/deploy
curl -fsSLO "$url/compose.yml"
curl -fsSL "$url/clawdigger.example.yml" -o clawdigger.yml
```

Die Schlüsseldatei der App kommt nach `secrets/github-app.pem`, der API-Schlüssel in
die Datei `secrets/anthropic-api-key`. Lege in der
[Claude Console](https://platform.claude.com/) am besten einen eigenen Schlüssel mit
Ausgabenlimit an, dann gibt es eine zweite Grenze.

Die Container laufen als Benutzer 10001. Nur dieser soll die Schlüssel lesen können:

```sh
sudo chown -R 10001 secrets && sudo chmod 500 secrets && sudo chmod 400 secrets/*
```

Nur der Container `broker` bekommt diese beiden Schlüssel. Der Dienst fragt ihn nach Token, die eine Stunde,
für ein aktives Repository und für einen Zweck gelten, und schickt seine Anfragen an Claude durch ihn. Die
Container, die Dateien von Fremden lesen, `engine-1` bis `engine-4` und `checkers`, erreichen weder die Schlüssel noch ein Netz.

In `clawdigger.yml` trägst du App-ID und Repositorys ein. Alles andere hat Vorgaben,
die in der Datei erklärt sind. Reviews sind auf Englisch, solange ein Repository in
seiner `.clawdigger.yml` keine andere Sprache nennt.

**Eigener GitHub Enterprise Server:** Lege die App dort an und setze `github.url` auf
seine Adresse. Ohne diese Zeile nutzt der Dienst github.com. Mit einem echten Server
ist das noch nicht getestet.

## 3. Starten

```sh
docker compose up -d
docker compose logs -f service
```

Das Log zeigt, wie viele offene Pull Requests der Dienst auslässt: Beim ersten Start
merkt er sie sich nur. Ab dann prüft er jeden neuen Pull Request, fünf Minuten nach
dem letzten Push. Entwürfe warten, bis sie bereit sind.
Wird ein Pull Request vor dem Start seines Reviews gemergt oder geschlossen, gibt es keins.

```sh
docker compose exec service /program check                     # Schlüssel und Rechte prüfen, kostet nichts
docker compose exec service /program status                    # Limits und Aufträge
docker compose exec service /program show 12                   # Review zu Auftrag 12
docker compose exec service /program review owner/name#34      # von Hand hinzufügen
docker compose exec service /program review -force owner/name#34
docker compose run --rm --no-deps --entrypoint clawdigger-checkers checkers test    # laufen alle Prüfer?
```

`-force` startet auch, wenn ein weiches [Limit](#limits) erreicht ist, und `-deep` liest die ganze Änderung mit dem
besseren Modell. Beide stehen vor dem Namen des Repositorys.

## Einstellungen im Repository

Die Datei `.clawdigger.yml` in einem Repository ändert das Review dort. Sie kann auch als
`config.yml` im Verzeichnis `.clawdigger` liegen, neben [deinen eigenen Regeln](#eigene-regeln). Gelesen
wird beides nur aus dem Ziel-Branch, nie aus dem Pull Request.

Gibt es beide Dateien, zählt nur `.clawdigger.yml`, und aus der anderen wird nichts ergänzt. Der Guide im
Pull Request und die Seite des Repositorys auf der Webseite weisen dann darauf hin.

[`clawdigger_default.yml`](../internal/starter/clawdigger_default.yml) enthält alle Einstellungen mit ihren
Vorgaben. Kopiere sie als `.clawdigger.yml` in dein Repository und ändere oder erweitere, was du
brauchst. Was in der Datei steht, hat Vorrang vor `review` in `clawdigger.yml`. Lösche also Zeilen, über
die die Installation entscheiden soll. Die Datei darf neuer sein als dein Dienst, siehe
[Unbekannte Einträge](#unbekannte-einträge). Ein Beispiel mit anderen Werten:

```yaml
language: German            # Vorgabe: English, jede Sprache mit ihrem englischen Namen
clean_code:
  principles: [DRY, KISS]   # oder "enabled: false"
ignore: [docs/generated/**] # zusätzlich zu Lock- und anderen erzeugten Dateien
effort: medium
requirements:
  need_parent: [SYS-*]      # StrictDoc: Anforderungen mit diesen UIDs brauchen einen Parent
  status: {enabled: true}   # Vorgabe: false, siehe „Status von Anforderungen“
  scope: {enabled: true}    # Vorgabe: false, siehe „Scope von @relation-Markern“
batch: [outside]            # wessen automatische Reviews über die Batch API laufen
rules: [openssf, kicad]     # Vorgabe: [openssf]. Auch vhdl, embedded, freertos, arduino, automotive,
                            # ears, sophist, incose, iso29148 oder eigene
after_push: true            # nach jedem Push den neuen Teil prüfen
approve:
  enabled: true             # Vorgabe: false, siehe „Pull Requests freigeben“
# model: ...                # nur Modelle, die die Installation erlaubt
# enabled: false            # keine Reviews in diesem Repository
```

[Clean-Code-Prinzipien](clean-code_de.md) erklärt die Kürzel für `principles`.

Für andere Sprachen als Deutsch und Englisch übersetzt das Modell des Guides beim ersten
Review einmal die festen Texte wie Überschriften und Checks. Bis dahin sind sie Englisch,
die Bilder der Schweregrade bleiben es. `review.language` in `clawdigger.yml` wirkt nicht mehr.

Hat die Datei einen Fehler, etwa `after_push: maybe`, startet kein Review, und `/program status` nennt die Zeile.

### Unbekannte Einträge

Enthält die Datei eine Einstellung oder einen Wert, den deine Version des Dienstes nicht kennt, zum Beispiel
einen neuen Namen unter `rules`, lässt der Dienst nur diesen Eintrag weg. Alle anderen gelten. Der Guide im
Pull Request, die Liste der Repositories und die Seite des Repositorys auf der Webseite zeigen eine Warnung,
die Webseite spätestens nach zehn Minuten. Guide und Seite nennen die Einträge mit ihrer Zeile.

- **Ein Tippfehler sieht genauso aus.** Sieh dir die Warnung also an: Mit `enabeld: false` laufen weiter Reviews.
- **Vorgabe statt leerer Liste:** Enthält eine Liste nur unbekannte Werte, gilt die Vorgabe.
- **Freigaben:** Solange unter `approve` ein unbekannter Eintrag steht, gibt der Dienst nichts frei und nimmt
  seine Freigaben zurück, denn der Eintrag könnte eine Einschränkung sein.
- **Viele unbekannte Einträge:** Bei mehr als 50 startet kein Review.
- **Auch in `clawdigger.yml`:** Die Übersicht der Webseite und das Log zeigen die Warnung. Eine falsch geschriebene
  Einschränkung gilt nicht: Mit `limit:` statt `limits:` gelten die Vorgaben der Limits. Sieh also nach jeder
  Änderung in die Übersicht. Mit `sign_inn:` statt `sign_in:` startet die Webseite nicht, und `sign_in` ohne eine
  Methode, die der Dienst kennt, verhindert den ganzen Start.

### Eigene Regeln

Schreib deine Regeln in Markdown-Dateien unter `.clawdigger/rules` und nenne sie in den Einstellungen:

```yaml
rules:
  - embedded                            # bringt ClawDigger mit
  - file: .clawdigger/rules/general.md  # bei jeder Änderung
  - file: .clawdigger/rules/go-api.md   # nur, wenn die Änderung solche Dateien enthält
    paths: ["api/**/*.go"]
```

Eine Regel ist am besten eine Frage mit eigenem Kürzel. Befunde nennen dieses Kürzel. Nimm also eines,
das die [Regeln von ClawDigger](../internal/review/rules) nicht verwenden:

```markdown
# Regeln für unsere API

- **API-01** Gibt ein Handler interne Fehlertexte an den Client weiter?
- **API-02** Hat jede neue Route einen Eintrag in `docs/api.md`? Routen unter `/internal` brauchen keinen.
```

- **Nur aus dem Ziel-Branch:** Ein Pull Request kann die Regeln für sein eigenes Review nicht ändern. Neue
  Regeln wirken, sobald sie gemergt sind.
- **Zusätzlich:** Deine Regeln ergänzen die von ClawDigger und ersetzen keine. Die Gegenprüfung gilt auch
  für sie. Limits, Modelle und die Freigabe können sie nicht ändern.
- **Schweregrad:** Ein Verstoß gegen eine Konvention ist `low`, außer er hat schlimmere Folgen oder deine
  Regel nennt eine Stufe.
- **Länge:** Alle Dateien zusammen dürfen 20.000 Zeichen haben. Jedes Review, zu dem sie passen, bezahlt
  dafür.
- **Fehler:** Fehlt eine Datei, ist sie leer oder zu lang, startet kein Review, und der Check nennt den Grund.
  Eine Datei im Verzeichnis, die die Einstellungen nicht nennen, hat keine Wirkung.

### In Pull Requests schreiben

```yaml
publish: [besitzer/name]   # in clawdigger.yml
```

Starte den Dienst danach neu: `docker compose up -d --force-recreate`. In diesen
Repositories erscheint jedes fertige Review im Pull Request:

- **Reviewer's Guide:** ein Kommentar, der die Änderung beschreibt, mit Ergebnis,
  Prüfern, Kosten und Tokens. Das nächste Review des Pull Requests ersetzt ihn.
- **Review:** das Ergebnis und eine Liste aller Befunde mit Schweregrad und Link zum
  Kommentar an der Zeile. Befunde sind aufgeklappt, solange sie offen sind, und zugeklappt,
  wenn sie erledigt sind. Ohne Befunde gibt es kein Review. Es blockiert nie und gibt nur frei,
  wenn du das [einschaltest](#pull-requests-freigeben).

Die App braucht *Pull requests: Read and write*. Änderst du das Recht später, musst du es
auf GitHub für die Installation bestätigen. Der Dienst nutzt das Schreibrecht nur für diese
Kommentare, alles andere läuft mit einem Token, das nur lesen kann. Klappt das Schreiben
nicht, versucht er es noch viermal. `/program status` nennt den Grund.

Ein früheres Review lässt sich nachträglich schreiben, ohne ein neues zu bezahlen:

```sh
docker compose exec service /program publish 3                 # schreibt das Review von Auftrag 3
```

Alle, die das Repository lesen können, sehen dann Befunde und Kosten. Die Beschreibung
schreibt ein kleines Modell (`guide.model`, rund ein Cent je Review).

### Zustand bei den Checks

Mit dem Recht *Checks: Read and write* erscheint jedes Review in den Repositories unter `publish`
auch bei den Checks seines Commits, unter dem Namen `ClawDigger`: erst wartend, dann laufend, am
Ende mit dem Ergebnis und der Zahl der offenen Befunde. So siehst du schon vor dem Review, dass
der Dienst arbeitet. Der Zustand folgt innerhalb einer Minute. Ein wartendes Review zeigt, in wie
vielen Minuten es startet, oder wie lange es schon wartet, wenn andere zuerst an der Reihe sind. Ein
Push lässt die Zeit neu beginnen. Sofort startest du es mit `@clawdigger review` oder mit *Jetzt
starten* auf der [Webseite](#webseite). Ist `web.address` eingetragen, verlinkt der Check auf diesen
Knopf, solange das Review wartet. Diese Adresse sieht dann jeder, der den Check sieht. GitHub
selbst zeigt Knöpfe nur in fertigen Checks. Ein laufendes Review listet seine Schritte auf und zeigt, bei
welchem es ist. Dazu kommen die Titel der bisher gefundenen Kandidaten. Die Gegenprüfung
verwirft einige davon. Danach und auch am Ende zeigt der Eintrag, welche.

Der Eintrag ist grün, wenn kein blockierender Befund offen ist, sonst neutral. Beides hält keinen
Merge auf, und Grün allein ist keine Freigabe. Scheitert ein Review oder wird es abgelehnt, ist der
Eintrag ebenfalls neutral.

Ergänzt du das Recht später, bestätige es für die Installation. Der Dienst bemerkt es innerhalb
einer Stunde. Ohne das Recht funktioniert alles andere genauso.

### Nach einem Push

Ein Push nach einem Review startet ein weiteres, wieder erst fünf Minuten nach dem letzten
Push. Sobald jeder offene Befund auf GitHub eine Antwort hat oder seine Unterhaltung geschlossen
ist, reicht eine Minute (`quiet_minutes_answered`). Antworten bemerkt der Dienst, wenn er GitHub
fragt, einmal pro Minute.

Solange ein Pull Request einen Merge-Konflikt hat, warten automatische Reviews, auch das erste, und
der Eintrag in den Checks sagt das. Sonst bräuchte die Auflösung des Konflikts ein zweites Review. Das
Review startet von selbst nach dem Push, der den Konflikt löst, oder wenige Minuten, nachdem eine
Änderung am Ziel-Branch ihn beendet hat. `@clawdigger review` startet es sofort. Wird ein Pull
Request zum Entwurf, während sein Review wartet, wird er geprüft, sobald er wieder bereit ist.

Nach einem Push wird nur der neue Teil gelesen, ohne das, was aus dem Ziel-Branch kam. Dazu sieht der
Dienst nach jedem Befund, der noch offen ist:

- **Behoben:** Der Kommentar an der Zeile bekommt den Vermerk „Behoben mit Commit …“ mit dem
  Grund, der Befund wird eingeklappt. Mit einem zusätzlichen Recht schließt der Dienst auch die
  Unterhaltung, siehe unten.
- **Noch offen:** kein zweiter Kommentar. Der Befund bleibt in der Liste des neuesten Reviews.
- **Neue Befunde:** Sie kommen als weiteres Review, das dann die Liste trägt.
- **Von Hand geschlossen:** Eine Unterhaltung, die jemand als erledigt markiert hat, zählt als
  erledigt. Die Liste, das Ergebnis und der Eintrag in den Checks zeigen das nach ein bis zwei
  Minuten, ohne ein weiteres Review. Das gilt auch, wenn jemand die Unterhaltung wieder öffnet.

**Kosten:** Den Code um eine Änderung herum zu lesen kostet mehr als die Änderung selbst. Ein Push
mit bis zu 400 neuen Zeilen bekommt darum eine Suche und eine Gegenprüfung, statt drei Suchen wie beim
ersten Review. Rechne dafür mit rund einem halben Dollar mit `claude-sonnet-5-6`, bei großen Projekten
auch mehr.

Pushes nur mit erzeugten Dateien oder Daten starten kein Review, außer eine `Cargo.lock` bringt etwas
Neues zu melden, siehe unten bei der Liste bekannter Lücken. `after_push: false`
schaltet diese Reviews aus. Ein einzelnes geht dann mit `@clawdigger review` im Pull Request.

**Unterhaltungen schließen (freiwillig):** GitHub lässt eine App eine Unterhaltung nur dann
schließen, wenn sie Code schreiben darf. Möchtest du das, stelle in der App *Contents: Read and
write* ein und bestätige es für die Installation. Der Dienst nutzt dieses Recht nur
dafür und um eine [Einstellungsdatei vorzuschlagen](#repositories-aktivieren): git und alle übrigen
Anfragen behalten ihre kleineren Tokens. Wer an den privaten
Schlüssel der App kommt, könnte dann aber Code hochladen. Schütze deinen Hauptbranch mit einer
Regel, die auch für Apps gilt. Ohne das Recht bleiben die Unterhaltungen offen.

### Pull Requests freigeben

```yaml
approve:                    # in der .clawdigger.yml des Repositorys
  enabled: true
```

Für `approve` zählt die Datei im Standard-Branch, auch für Pull Requests in andere Branches. Eine Änderung
wirkt innerhalb von zehn Minuten. Der Dienst muss in dem Repository außerdem Kommentare schreiben
dürfen. Dort gibt die App einen Pull Request frei, und GitHub zeigt neben ihrem Namen einen grünen
Haken. Darüber entscheiden feste Regeln, nie das Modell. Alle müssen erfüllt sein:

- Der neueste Commit hat ein fertiges Review, gegen denselben Ziel-Branch. Wurde nur der Ziel-Branch
  hineingemergt, reicht das Review davor.
- Jeder Befund ist behoben oder seine Unterhaltung geschlossen, auch die kleinen. Alle anderen
  Unterhaltungen im Pull Request sind ebenfalls geschlossen.
- Die Checks des Commits sind grün: Keiner ist gescheitert oder läuft noch, und mindestens einer
  hat bestanden. Übersprungene spielen keine Rolle, abgebrochene zählen als gescheitert.
- Der Pull Request ist kein Entwurf, kommt nicht aus einem Fork und wurde nicht von der App selbst
  geöffnet.
- Er ändert keine Dateien, die das Review nicht liest: Lock-Dateien, andere erzeugte Dateien und die
  unter `ignore`. Hier zählen wie beim Review selbst die Einstellungen im Ziel-Branch. Eine
  ausgelassene Datei gilt als ungelesen, bis der Befehl `review deep` die ganze Änderung liest.
- Er ändert keine Dateien, die nur ein Mensch freigeben darf. Als Vorgabe sind das die Workflows und
  Einstellungen von GitHub, `CODEOWNERS`, die Einstellungen von ClawDigger und Änderungen an Datenbanken und
  Infrastruktur. `not_files` ersetzt diese Liste. Enthält deine die `.clawdigger.yml`, gehört das
  Verzeichnis `.clawdigger` immer dazu:

```yaml
approve:
  enabled: true
  not_files: [.github/**, CODEOWNERS, docs/CODEOWNERS, .clawdigger.yml, .clawdigger/**, "**/migrations/**", "**/*.sql", "**/*.tf"]
```

Die Muster schreibst du wie bei `ignore`, sie sind aber strenger: Groß- und Kleinschreibung spielt
keine Rolle, und ein Muster, das einen Ordner nennt, erfasst immer alles darin.

Ein neuer Push hebt die Freigabe innerhalb einer Minute auf, ebenso alles andere, was eine Regel
verletzt, etwa eine wieder geöffnete Unterhaltung. Mit Webhooks dauert es nach einem Push meist nur
wenige Sekunden, außer der Dienst ist gerade mit einem anderen Repository beschäftigt. Noch
schneller ist GitHub selbst, wenn du im Ruleset des Branches *Dismiss stale pull request approvals
when new commits are pushed* einschaltest. Das gilt dann auch für Freigaben von Menschen. Mit
Webhooks bemerkt der Dienst einen Check, der später scheitert oder im zweiten Anlauf besteht, unter
Umständen erst nach zehn Minuten. Verwirfst du die Freigabe selbst, kommt sie für diesen Commit
nicht wieder. Schaltest du die Einstellung aus, bleiben bestehende Freigaben stehen. Unter `review`
in der `clawdigger.yml` ist dieselbe Einstellung die Vorgabe für alle Repositories. Das Log des
Dienstes nennt zu jedem Commit, warum er keine Freigabe hat.

**Vor dem Einschalten:** Einschalten kann es jeder, der die `.clawdigger.yml` oder das Verzeichnis `.clawdigger` im Standard-Branch
ändern darf. Schütze diesen Branch deshalb. Verlangt ein Branch eine Freigabe vor dem Merge, kann
die der App mitzählen und den Blick eines Menschen ersetzen. Wer einen Pull Request geöffnet hat,
kann die Befunde selbst schließen, wenn GitHub ihn Unterhaltungen schließen lässt, und bekommt dann
die Freigabe ohne eine Korrektur. Die Regeln stützen sich auf das Review eines Sprachmodells, das
manches übersieht. Es liest auch den Text des Pull Requests, der versuchen könnte, es zu
beeinflussen.

Die App braucht *Checks: Read and write*, in einem privaten Repository auch *Commit statuses:
Read-only*. Ist der Branch geschützt und dürfen nur bestimmte Personen Reviews verwerfen, nimm die
App dort auf.

### Befehle im Pull Request

In den Repositories unter `publish` liest der Dienst auch Kommentare. Schreibe den Befehl an
den Anfang einer Zeile in die Unterhaltung des Pull Requests:

| Befehl | Wirkung |
|---|---|
| `@clawdigger review` | prüft das Neue. Gab es noch kein Review oder keinen neuen Commit, liest es die ganze Änderung, zu vollen Kosten |
| `@clawdigger review deep` | liest die ganze Änderung noch einmal mit dem besseren Modell (`deep.model`) |
| `@clawdigger review force` | wie `review`, auch über die Limits hinaus. `review deep force` geht auch |
| `@clawdigger guide` | schreibt den Reviewer's Guide neu |
| `@clawdigger resolve` | schließt alle offenen Unterhaltungen des Dienstes, braucht das Recht von oben |
| `@clawdigger help` | listet die Befehle auf |

- **Name:** Der Bot heißt wie deine GitHub App in ihrer Adresse `github.com/apps/NAME`. GitHub
  schlägt ihn beim Tippen vielleicht nicht vor. Er funktioniert trotzdem.
- **Wer:** nur Maintainer. `people.commands` und `people.deep` in `clawdigger.yml` nehmen auch
  `collaborators` und `outside`. Alle in diesen Gruppen können dein Geld ausgeben, auch mit
  `force`. Befehle von anderen übergeht der Dienst ohne Antwort.
- **Gesehen:** Ein Befehl, den der Dienst ausführt, bekommt zuerst ein 👀, auch während noch ein
  anderes Review läuft. Lehnt GitHub es ab, steht das im Log. Dann braucht die App vielleicht auch
  *Issues: Read and write*. Ohne das 👀 funktionieren die Befehle genauso.
- **Limits:** Hält ein Limit ein automatisches Review auf, schreibt der Dienst das einmal und nicht
  nach jedem Push wieder, bis das nächste Review fertig ist. Wer ein Review anfordert, bekommt immer
  eine Antwort.
- **Wann:** Der Dienst sieht einmal je Minute nach und antwortet mit einem Kommentar. Reviews auf
  Befehl warten nicht auf Batches und prüfen auch Entwürfe und Pull Requests von Personen, die
  sonst nicht geprüft werden.
- **Wo:** Kommentare an einer Codezeile und Texte von Reviews liest er nicht, auch keine Befehle,
  die erst später in einen Kommentar geschrieben wurden.

Passt ein Review nicht in die Limits oder muss es darauf warten, sagt der Dienst das im Pull
Request. Ist es ein weiches Limit, nennt er auch den Befehl, der es trotzdem startet.

### Limits

`limits` in der `clawdigger.yml` enthält die Dollar für 5 Stunden, eine Woche und einen Monat, und welche davon hart sind:

```yaml
limits:
  five_hours: 6
  week: 23
  month: 100
  hard: [month]    # [] ist die Vorgabe: alle sind weich
```

| | Weiches Limit | Hartes Limit |
| --- | --- | --- |
| Neues Review | wartet, bis seine Schätzung passt | genauso |
| Laufendes Review | wird fertig und kann das Limit überschreiten | hält vor der Anfrage an, die es überschreiten könnte, und macht später mit den bisherigen Antworten weiter |
| `@clawdigger review force` | startet es trotzdem | hilft nicht |

- **Vor jeder Anfrage** vergleicht der Dienst ein hartes Limit mit dem, was sie höchstens kosten kann. Er hält darum etwas
  zu früh an, bis etwa einen halben Dollar. Unter 2 Dollar ist ein hartes Limit deshalb nicht sinnvoll.
- **Was verloren geht:** Eine unterbrochene Suche beginnt von vorn und wird noch einmal bezahlt. Ist selbst ein ganzes Limit
  für eine einzige zu niedrig, gibt der Dienst auf und sagt das.
- **Batches**, die Claude schon hat, werden auf jeden Fall bezahlt. Sie können ein hartes Limit etwas überschreiten.
- **Tippfehler** sind hier Fehler, und der Dienst startet nicht. Sonst könnte ein Limit weich sein, ohne dass du es
  merkst. An anderen Stellen werden unbekannte Einträge nur ausgelassen und gemeldet.
- **Andere Programme** mit demselben Schlüssel zählen hier nicht. Setze darum auch in der Claude Console ein Limit für ihn.

Starte den Dienst nach einer Änderung neu: `docker compose restart service`. Bei einer Installation aus dem Quelltext
fragt `deploy/install.sh limits` alles ab und startet ihn neu.

### Mehrere Reviews gleichzeitig

```yaml
reviews_at_once: 2    # in clawdigger.yml, von 1 bis 4
```

So viele Reviews laufen nebeneinander, jedes in einem eigenen Container, `engine-1` bis `engine-4`. Alle vier Container
laufen immer, brauchen ohne Review aber fast nichts. Mit einem kann jeder bis zu 2 GB Arbeitsspeicher belegen.

- Mehr davon helfen nur, wenn viele Pull Requests warten.
- Ein Pull Request hat nie zwei Reviews gleichzeitig.
- Alle zusammen halten die Limits ein. Ein neues Review lässt auch Platz für das, was die anderen wohl noch kosten.

Starte den Dienst nach einer Änderung neu: `docker compose restart service`.

### Webhooks

Ohne Webhooks fragt der Dienst GitHub einmal pro Minute. Mit ihnen meldet GitHub Neues selbst:
Ein Befehl wie `@clawdigger review` wirkt dann nach Sekunden. Automatische Reviews warten
weiterhin `quiet_minutes` nach dem letzten Push, oder kürzer, sobald
[alle Befunde beantwortet sind](#nach-einem-push).

Du brauchst einen Namen im Internet und einen Reverse Proxy mit HTTPS. Ein eigener Container
empfängt die Webhooks. Er prüft die Signatur von GitHub und sagt dem Dienst nur, in welchem
Repository er nachsehen soll. Er hat keine Datenbank, keinen API-Schlüssel, keinen Schlüssel
der App und nicht einmal deine Einstellungen.

Für den Nginx Proxy Manager gibt es auch eine Anleitung mit einer Prüfung nach jedem Schritt:
[Webhooks hinter dem Nginx Proxy Manager](webhooks-nginx-proxy-manager_de.md).

**1. Empfänger.** Erzeuge ein Geheimnis und trage die Adresse in deinem Netz in die Datei `.env`
ein. Ist die Webseite an, stehen in `COMPOSE_PROFILES` beide Namen:

```sh
openssl rand -hex 32 | sudo tee secrets/webhook-secret > /dev/null
sudo chown 10001 secrets/webhook-secret && sudo chmod 400 secrets/webhook-secret
```

```sh
COMPOSE_PROFILES=web,webhook
CLAWDIGGER_WEBHOOK_ADDRESS=192.168.1.20    # ohne diese Zeile nur auf dem Rechner selbst
CLAWDIGGER_WEBHOOK_PORT=8081
```

Danach `docker compose up -d`.

**2. Reverse Proxy.** Er soll nur `POST /webhook` an diesen Port durchlassen. **Gib nie den Port
der Webseite nach außen frei.** Für Nginx Proxy Manager:

- *Details*: dein Name, Schema `http`, Adresse des Rechners, Port `8081`. *Cache Assets* und
  *Websockets Support* bleiben aus: Mit *Cache Assets* kommen Pfade wie `/web.css` am Filter
  vorbei.
- *SSL*: ein Zertifikat, *Force SSL*. Prüfe nach dem Speichern, ob *Force SSL* noch an ist.
- *Custom locations*: leer.
- *Advanced*: der Inhalt von
  [deploy/nginx-proxy-manager.conf](../deploy/nginx-proxy-manager.conf). Das weist alle anderen
  Pfade und Methoden ab, alle Absender außer GitHub und alles über 5 MB. Bringe die Adressen
  darin vorher auf den neuesten Stand, der Befehl steht in der Datei.

Zeigt das Log des Proxy Hosts bei Zustellungen von GitHub eine private Adresse als *Client*, sieht
der Proxy den echten Absender nicht, zum Beispiel wegen NAT von Docker oder vom Router. Behebe das
oder entferne die Zeilen `allow` und `deny all;`. Dasselbe gilt für Cloudflare davor: Schalte
dessen Proxy für diesen Namen aus (*DNS only*). Die Signatur schützt in jedem Fall.

Eine Begrenzung der Anfragen ist freiwillig. Die Zone passt nicht in *Advanced*, sie braucht die
Datei `/data/nginx/custom/http_top.conf` von Nginx Proxy Manager:

```nginx
limit_req_zone $binary_remote_addr zone=clawdigger:1m rate=5r/s;
```

Dann kommen in `location = /webhook` dazu: `limit_req zone=clawdigger burst=20 nodelay;` und
`limit_req_status 429;`.

**3. GitHub App.** In den Einstellungen der App:

- *General*, *Webhook*: *Active*, URL `https://webhook.example.com/webhook`, das Geheimnis aus der
  Datei, *SSL verification* an.
- *Permissions & events*, *Subscribe to events*: *Pull request*, *Issue comment* (braucht das
  Recht *Issues*) und *Pull request review thread*.

Unter *Advanced*, *Recent Deliveries* zeigt GitHub jede Zustellung samt Antwort. 202 heißt, dass
der Dienst im Repository nachsieht, 200, dass nichts zu tun war, 401, dass das Geheimnis nicht
stimmt, 403, dass der Proxy den Absender abgewiesen hat.

GitHub wiederholt einen verlorenen Webhook nicht. Darum sieht der Dienst weiterhin selbst nach,
alle zehn Minuten. Kommt einen Tag lang kein Webhook an, wieder einmal pro Minute.

### Webseite

Eine Seite in deinem Netz zeigt die Reviews mit ihren Befunden, die Warteschlange, die
Limits, den Verbrauch je Tag und die Repositories mit ihren Kosten. Als Vorgabe ist sie
aus. Trage die Adresse des Rechners in die Datei `.env` neben `compose.yml` ein:

```sh
COMPOSE_PROFILES=web
CLAWDIGGER_WEB_ADDRESS=192.168.1.20    # ohne diese Zeile nur auf dem Rechner selbst
CLAWDIGGER_WEB_PORT=8080
```

Nach `docker compose up -d` steht die Seite unter `http://192.168.1.20:8080`.

**Die Seite braucht eine Anmeldung:** Ohne die [Anmeldung](#anmeldung-auf-der-webseite) startet sie
nicht, und `docker compose logs web` nennt den Grund. Willst du keine, schreibe `open_to_everyone: true`
unter `web` in die `clawdigger.yml`. Dann gilt: Wer diese Adresse erreicht, liest die Befunde, auch
die aus privaten Repositories, kann Repositories aktivieren und pausieren, wartende
Reviews sofort starten und [Reviews ganzer Repositorys](#review-eines-ganzen-repositorys) starten, die bis zu deinen
Limits Geld kosten. Trage in beiden Fällen nie eine Adresse ein, die im Internet offen ist. Die Seite läuft in einem eigenen Container ohne
die Schlüssel des Dienstes und ohne Zugriff auf die Datenbank. Sie fragt für alles den Dienst, und der prüft jeden Auftrag.

Die Links oben rechts führen zum Repository von ClawDigger selbst. Für die Zahl der Sterne fragt
der Container GitHub höchstens alle sechs Stunden; ohne Zugang zum Internet fehlt sie.

Unter dem Namen steht die Version, die gerade läuft, und ob es eine neuere gibt, mit einem Link zu
deren Release Notes. Danach fragt der Container GitHub höchstens einmal in der Stunde. Die Seite
installiert nichts, siehe *Update* unter [Gut zu wissen](#gut-zu-wissen). Die Seite zum Anmelden zeigt die Version nicht.

Die Seite aktualisiert sich selbst, solange sie offen ist. Änderungen erscheinen nach etwa zwei Sekunden,
und was du gerade eintippst, bleibt stehen. Das macht ein kleines Skript von ClawDigger über eine normale Verbindung
(Server-Sent Events), ein Reverse Proxy braucht dafür keine WebSockets. In einem Browser ohne Skripte wird die Seite
ab und zu neu geladen.

*Repositories* zeigt die Repositories aus `clawdigger.yml` und alle anderen, in denen die GitHub App
installiert ist, siehe [Repositories aktivieren](#repositories-aktivieren). Unter *Details* steht, welche
Befehle wie oft liefen, wer sie ausgelöst hat, mit welchen Modellen und zu welchen Kosten.
Reviews, die angefordert wurden, bevor das festgehalten wurde, stehen dort als *nicht
festgehalten*.

*Jetzt starten* in der Warteschlange startet ein Review sofort, das auf weitere Pushes, auf seinen
nächsten Versuch oder auf die Batch API wartet. Es macht dasselbe wie
`@clawdigger review`: Die Limits gelten weiter, und ein Review in der Batch API läuft ohne sie
weiter, zum vollen Preis.

Unter *Details* kannst du ein Repository auch **pausieren**:

- Neues wird nicht geprüft. Ein begonnenes Review läuft noch zu Ende und wird geschrieben.
- Ein neuer Pull Request bekommt einmal einen Kommentar, der das sagt, ebenso jeder Befehl.
- Beendest du die Pause, starten die ausgelassenen Reviews offener Pull Requests von selbst,
  im Rahmen der Limits. Befehle müssen noch einmal geschrieben werden.

Die Kommentare erscheinen nur in Repositories, in denen der Dienst schreibt.

Für einen Namen wie `clawdigger.lan` statt der IP-Adresse ergänze in `clawdigger.yml`:
`web: {names: [clawdigger.lan]}`.

### Repositories aktivieren

Installierst du die GitHub App in einem weiteren Repository, erscheint es von selbst unter
*Repositories*, spätestens nach zehn Minuten oder sofort mit *Liste aktualisieren*. Es ist zunächst
**nicht aktiviert**: Der Dienst prüft dort nichts, schreibt nichts und kostet nichts. Auf der Seite
wählst du:

- **Aktivieren:** als stünde das Repository in `clawdigger.yml` unter `repositories` und `publish`.
- **Aktivieren, aber nichts auf GitHub schreiben** (unter *Details*): Die Ergebnisse stehen nur auf
  der Seite.
- **Deaktivieren:** beendet beides. Ein begonnenes Review läuft noch zu Ende, wird aber nicht mehr
  geschrieben.

Das wirkt nach etwa einer Minute, ohne Neustart. Pull Requests, die dann schon offen sind, werden
nur auf Befehl geprüft. Die Repositories aus `clawdigger.yml` bleiben aktiv wie bisher, die Seite
kann sie nur pausieren. Die Auswahl steht in der Datenbank und bleibt bei einem Repository, das einen neuen Namen
bekommt.

Aktivierst du ein Repository ohne Einstellungsdatei, öffnet der Dienst **einen Pull Request**, der die
Datei mit dem Inhalt von [`clawdigger_default.yml`](../internal/starter/clawdigger_default.yml) anlegt. Ihre
Werte haben Vorrang vor `review` in `clawdigger.yml`. Schließt du ihn, öffnet der Dienst keinen
weiteren. Dafür braucht die App *Contents* und *Pull requests: Read and write*. Ohne diese Rechte zeigt
*Details* einen Link, um die Datei auf GitHub anzulegen, ebenso bei Repositories aus
`clawdigger.yml` und bei solchen, in denen nichts geschrieben wird.

### Mehrere Konten

Eine Installation kann für mehrere Konten arbeiten, zum Beispiel für dich und deine Organisationen. Eine **private** App
lässt GitHub nur von dem Konto installieren, dem sie gehört. Deshalb sind es drei Schritte:

1. Nenne die Konten, mit `deploy/install.sh accounts` oder in `clawdigger.yml`, und starte danach `broker` und `service` neu:

   ```yaml
   github:
     accounts: [meine-organisation, noch-eine]
   ```

2. Mach die App öffentlich: in ihren [Einstellungen](https://github.com/settings/apps), *Advanced*, *Make public*.
3. Öffne `https://github.com/apps/NAME-DER-APP/installations/new` und wähle die Organisation, dann *Only select
   repositories*. Gehört dir die Organisation nicht, fragt GitHub jemanden, dem sie gehört.

Danach erscheinen die Repositories auf der Webseite, wo du sie [aktivierst](#repositories-aktivieren).

**Was heißt öffentlich?** Alle auf GitHub sehen den Namen der App und können sie installieren. Dein Code, deine Reviews und
deine Webseite werden nicht öffentlich. ClawDigger arbeitet nur für die Konten in den Einstellungen und für die Besitzer der
Repositories dort. Das prüft der Container mit den Schlüsseln. Für andere liest er also nichts, und sie kosten nichts. Die
Webseite und `check` nennen nur bis zu zehn von ihnen, falls du ein Konto vergessen hast.

### Anmeldung auf der Webseite

Man meldet sich mit seinem GitHub-Konto an, mit Name und Passwort oder wahlweise mit beidem. Das
Passwort ist für den Fall gedacht, dass GitHub nicht erreichbar ist. Sobald eins von beiden
eingerichtet ist, lässt sich ohne Anmeldung nichts mehr ansehen oder ändern.

Für den Nginx Proxy Manager gibt es auch eine Anleitung mit einer Prüfung nach jedem Schritt:
[Webseite mit Anmeldung hinter dem Nginx Proxy Manager](web-page-nginx-proxy-manager_de.md).

**GitHub.** In den Einstellungen deiner GitHub App:

1. *General*, *Redirect URI*: die Adresse der Seite wie in deinem Browser, mit
   `/sign-in/github/callback` am Ende, zum Beispiel
   `https://clawdigger.example.com/sign-in/github/callback`. Sie muss genau übereinstimmen.
   GitHub muss sie nicht erreichen, nur dein Browser. *Request user authorization (OAuth) during
   installation* bleibt aus.
2. Notiere die *Client ID*. Sie ist nicht die App-ID.
3. *Credentials*, *Client secrets*, *New secret*. Es kommt in eine Datei neben `compose.yml`, nicht in den
   Ordner `secrets`, den die Webseite nicht lesen kann:

```sh
sudo install -d -m 500 -o 10001 web-secrets
sudo sh -c 'umask 077; cat > web-secrets/github-client-secret'    # einfügen, Enter, Strg+D
sudo chown 10001 web-secrets/github-client-secret
```

**Passwort.** Dieser Befehl fragt nach einem neuen Passwort mit mindestens 12 Zeichen und gibt
seinen Hash aus:

```sh
docker compose run --rm --no-deps web password
```

Danach in `clawdigger.yml`:

```yaml
web:
  address: https://clawdigger.example.com    # wie im Browser, ohne Pfad
  sign_in:
    github:
      client_id: Iv23...
      client_secret_file: /run/web-secrets/github-client-secret
      accounts: [dein-name, kollegin]        # nur diese GitHub-Konten
    password:
      name: admin
      hash: v1:...                           # die Zeile, die der Befehl ausgegeben hat
```

Lass `github` oder `password` weg, wenn du es nicht willst. Danach
`docker compose up -d --force-recreate service web`. Beide brauchen die Änderung: Die Webseite zeigt das
Formular, und der Dienst entscheidet, wer sich anmelden darf.

- **Konten:** nur die in der Liste, mit ihrem Namen auf GitHub oder ihrer Nummer. Sie alle dürfen
  auf der Seite alles. Rechte in den Repositories spielen keine Rolle.
- **Namen können den Besitzer wechseln:** Benennt jemand sein Konto um, kann jeder den alten Namen
  nehmen. ClawDigger merkt sich deshalb die Nummer des Kontos, das sich zuerst unter einem Namen
  anmeldet, und lehnt später jedes andere ab. Kein Befehl löscht diese Nummer. Soll der Name jetzt
  einer anderen Person gehören, trage statt des Namens die Nummer ihres Kontos in die Liste ein:
  `gh api users/NAME --jq .id`. Auch die Seite zeigt sie, wenn sie das Konto ablehnt. Eine Nummer ist
  von Anfang an sicher. Dasselbe gilt für `people.allow` in `clawdigger.yml`.
- **Gesperrte Namen:** Ein Name in `people.block` sperrt, wer ihn gerade trägt. Konten, die ab dann hier
  unter ihm auftauchen, bleiben auch nach einer Umbenennung gesperrt, ebenso das Konto, das ClawDigger
  sich gemerkt hat, als der Name erlaubt war. Hat sich jemand schon vor dem Sperren umbenannt, oder
  willst du nur ein Konto sperren, trage die Nummer ein.
- **Namen in Anführungszeichen:** Ein Name nur aus Ziffern braucht Anführungszeichen, etwa `"12345"`.
  Ohne sie ist er die Nummer eines anderen Kontos. Auch Namen wie `"on"` oder `"renovate[bot]"`
  brauchen sie.
- **HTTPS:** Ohne kann jeder, der in deinem Netz mithört, das Passwort lesen und eine Anmeldung
  übernehmen. Stelle einen Reverse Proxy mit Zertifikat vor die Seite, aber lass sie in deinem
  Netz: Ist derselbe Proxy aus dem Internet erreichbar, schützt ein Name, den es nur in deinem Netz
  gibt, nicht. Der Proxy braucht dann auch eine Liste der Adressen, die hinein dürfen (*Access
  Lists* im Nginx Proxy Manager). Prüfe vorher im Log des Proxy Hosts, ob Besucher aus dem Internet
  dort mit ihrer öffentlichen Adresse als *Client* stehen. Stehen sie mit einer privaten da, etwa
  wegen des NAT von Docker oder des Routers, lässt die Liste sie hinein. Der Proxy muss den Header `Host` weitergeben, der Nginx Proxy Manager macht das von
  selbst. Über `CLAWDIGGER_WEB_ADDRESS` bleibt der Port der Seite unverschlüsselt erreichbar.
  Sperre ihn mit einer Firewall für alle außer dem Proxy.
- **Falsche Passwörter:** Nach fünf hintereinander wird nur noch ein Versuch alle 30 Sekunden
  geprüft, für alle zusammen. GitHub geht dann weiterhin.
- **Dauer:** Eine Anmeldung gilt 24 Stunden. Ein Neustart der Webseite beendet alle. Entfernst du ein
  Konto aus der Liste, starte beide neu: `docker compose up -d --force-recreate service web`.

### API und MCP-Server

Programme lesen Reviews, Repositories, Limits und Verbrauch über eine API, Sprachmodelle wie Claude dasselbe über
einen MCP-Server (Streamable HTTP, Protokollversion 2026-07-28 und die früheren ab 2025-03-26). Mit passendem Token pausieren sie auch Repositories und starten Reviews. Beide sind in der Vorgabe aus. Sie brauchen die
[Anmeldung auf der Webseite](#anmeldung-auf-der-webseite), weil man dort die Token anlegt.

Ergänze in der Datei `.env`,
und lass andere Namen in `COMPOSE_PROFILES` stehen, etwa `webhook`:

```sh
COMPOSE_PROFILES=web,api
CLAWDIGGER_API_ADDRESS=192.168.1.20    # ohne diese Zeile nur auf dem Rechner selbst
CLAWDIGGER_API_PORT=8082
```

Nach `docker compose up -d` legst du auf der Webseite unter *Token* ein Token an. Es wird nur einmal angezeigt:

```sh
curl -H "Authorization: Bearer $TOKEN" http://192.168.1.20:8082/api/v1/status
claude mcp add --transport http clawdigger http://192.168.1.20:8082/mcp --header "Authorization: Bearer $TOKEN"
```

| API | MCP-Werkzeug | Antwort |
| --- | --- | --- |
| `GET /api/v1/status` | `get_status` | Version, Limits des Servers, was läuft oder wartet |
| `GET /api/v1/repositories` | `list_repositories` | Repositories mit Zustand und Kosten |
| `GET /api/v1/reviews` | `list_reviews` | beendete Reviews, mit `repository`, `pull_request`, `before` und `limit` |
| `GET /api/v1/reviews/ID` | `get_review` | ein Review mit seinen Befunden |
| `GET /api/v1/usage` | `get_usage` | Kosten je Tag, Repository und Modell, mit `days` |

Mit *lesen und schreiben*, und mit Budget, wo es Geld kostet. `REPO` steht für `/api/v1/repositories/owner/name`:

| API | MCP-Werkzeug | Was passiert | Budget |
| --- | --- | --- | --- |
| `PUT REPO/pause` | `pause_repository` | dort wird nichts Neues geprüft | nein |
| `DELETE REPO/pause` | `resume_repository` | die Pause endet | ja |
| `POST REPO/pulls/NUMMER/reviews` | `review_pull_request` | Review eines Pull Requests, mit `deep` | ja |
| `POST REPO/full-reviews` | `prepare_full_review` | schätzt das Review des ganzen Repositorys, mit `deep` | nein |
| `POST /api/v1/reviews/ID/start` | `start_full_review` | startet es, mit `max_dollars`, `batch`, `start_at` und `finish_by` | ja |
| `POST /api/v1/reviews/ID/stop` | `stop_full_review` | stoppt es, mit `at_once` | nein |
| `PUT REPO/activation` | | aktiviert das Repository, mit `write_on_github` | ja |
| `DELETE REPO/activation` | | deaktiviert es | nein |
| `POST /api/v1/repositories/search` | | holt die Liste der Repositories von GitHub | nein |
| `GET /api/v1/actions/ID` | `get_action` | was aus einer Aktion geworden ist | nein |

```sh
curl -H "Authorization: Bearer $TOKEN" --json '{"deep": false}' http://192.168.1.20:8082/api/v1/repositories/OWNER/NAME/pulls/12/reviews
```

`start` startet auch das Review eines Pull Requests, das noch wartet, etwa auf weitere Pushes. Eine Antwort wartet bis zu 12
Sekunden auf den Dienst. Dauert es länger, kommt 202, und `actions/ID` sagt den Rest. 403 heißt, dass das Token das nicht darf, und
409, dass der Dienst es abgelehnt hat.

Unter `http://192.168.1.20:8082/api/v1/docs` liest du im Browser, was die API kann, und probierst sie aus. *Authorize* nimmt
das Token an, und der Browser vergisst es mit der Seite. Die Seite lädt nichts aus dem Internet. Sie und die
Beschreibung für Programme, `GET /api/v1/openapi.json`, brauchen kein Token, enthalten aber keine Daten von dir.

- **Jeder verwaltet seine eigenen Token.** Du siehst, änderst und sperrst nur die, die du selbst angelegt hast. Eine Änderung
  gilt ab der nächsten Anfrage.
- **Was ein Token darf:** Für die API und für den MCP-Server wählst du getrennt zwischen *kein Zugriff*, *nur lesen* und *lesen und
  schreiben*. Einstellungen des Servers, Token und Freigaben von Pull Requests sind mit keinem erreichbar.
- **Budget:** Ein Token startet Reviews nur in seinem Monatsbudget, und die Limits des Servers gelten auch. Die Vorgabe ist 0,
  dann kann es keine starten, keine Pause beenden und kein Repository aktivieren. Der Dienst prüft das Budget vor jedem Review und vor jedem
  Teil eines ganzen Repositorys. Schätzungen können danebenliegen, ein einzelnes Review kann es also überschreiten.
  Automatische Reviews zählen nicht dagegen, auch nicht die, die beginnen, weil ein Token eine Pause beendet hat.
- **Was ein Token sieht:** Es liest die Repositories, die du auswählst. Das Recht gehört zur Nummer eines Repositorys auf
  GitHub: Es bleibt nach einer Umbenennung und geht nicht auf ein anderes Repository über, das den alten Namen übernimmt. Von Befunden, die Sicherheitslücken sein
  könnten, erfährt es nur, dass es sie gibt, wenn du nicht mehr erlaubst. Was der Dienst in einen Pull Request geschrieben hat, wird nicht
  zurückgehalten. Auch die Meldungen der Prüfer brauchen dieses Recht, weil sie niemand beurteilt hat. Die Limits in `status` gelten für den ganzen Server.
- **Ein Sprachmodell schickt das Gelesene an seinen Anbieter.** Titel und Befunde enthalten auch Text von Fremden,
  der es steuern wollen könnte. Die Antworten sagen das, aber das ist kein Schutz. Gib einem Token darum nur, was es braucht.
  Auch ohne Budget kann ein Sprachmodell das Review eines ganzen Repositorys vorbereiten, und du startest es auf der Webseite.
- **Wie lange:** Ein Token endet an dem Tag, den du wählst, sofort beim Sperren, und wenn sein Ersteller sich nicht
  mehr auf der Webseite anmelden darf. Nimmst du jemanden aus `clawdigger.yml` heraus, starte Dienst und Webseite neu:
  `docker compose up -d --force-recreate service web`. ClawDigger behält nur einen Hash davon, in der Datenbank.
- **HTTPS:** Ohne kann jeder das Token lesen, der in deinem Netz mithören kann. Stelle denselben Reverse Proxy
  davor wie bei der Webseite, mit derselben Liste von Adressen, und ergänze den Namen in `clawdigger.yml`:
  `api: {names: [clawdigger-api.example.com]}`. Danach `docker compose up -d --force-recreate api`. Die API antwortet nur
  unter diesem Namen und ihrer IP-Adresse.
- **Nicht für das Internet:** Claude im Web und auf dem Handy ruft MCP-Server aus dem Internet auf und erreicht diesen
  darum nicht. Claude Code auf einem Rechner in deinem Netz erreicht ihn.
- **Höchstens 60 Anfragen je Minute** und Token, danach kommt die Antwort 429.

### Review eines ganzen Repositorys

Auf der Seite eines Repositorys bereiten *Standard* und *Deep* ein Review aller Dateien in ihrem
jetzigen Stand vor. *Deep* nutzt das Modell aus `deep.model`. Zuerst siehst du die
voraussichtlichen Kosten, und nichts startet, bevor du sie bestätigst.

Die voraussichtlichen Kosten sind geschätzt. Mit jedem fertigen Teil eines ganzen Repositorys wird
die Schätzung besser, weil der Dienst dann seine eigenen Zahlen für das Modell nimmt. Es kann
trotzdem mehr kosten.

Dort wählst du auch, wie es läuft:

- **Batch API:** halber Preis, aber jeder Schritt des Modells wartet auf einen Batch, meist unter
  einer Stunde, höchstens 24. Bis zu 8 Teile warten gleichzeitig, trotzdem dauert ein Review viele
  Stunden. Kommt Anthropic innerhalb von 24 Stunden nicht zu einer Anfrage, läuft dieser eine
  Schritt zum vollen Preis.
- **Fertig bis etwa:** eine freiwillige Uhrzeit für die Batch API, höchstens einen Tag nach dem
  Start. Der Dienst rechnet ohne Batches mit 10 Minuten je Teil. Sobald der Rest nur noch knapp bis
  zu dieser Zeit passt, läuft er ohne Batches weiter, ein Teil nach dem anderen. Das kostet mehr,
  höchstens etwa so viel wie ohne Batch API. Eine Garantie ist es nicht: Die Limits gelten weiter,
  und Reviews von Pull Requests kommen weiterhin zuerst dran.
- **Geplant starten:** öffnet ein Feld für die Uhrzeit. Das Review startet, wenn es das nächste Mal
  so spät ist, in der Zeitzone des Containers (`TZ` in `.env`), und prüft den Commit der Schätzung.
  Bis dahin nimmst du es mit *Beenden* kostenlos zurück. Die vorgeschlagene Uhrzeit ist eine
  Einstellung in `clawdigger.yml`:

  ```yaml
  whole_repository:
    start_at: "04:00"
  ```

Beides lässt sich kombinieren. Für jedes Review eines ganzen Repositorys gilt:

- Das Review läuft in Teilen von rund 2000 Zeilen. Die Limits gelten vor jedem Teil. Sind sie
  verbraucht, wartet es und läuft von selbst weiter. Ein großes Repository kann also mehrere
  Tage dauern.
- Reviews von Pull Requests kommen zwischen zwei Teilen zuerst dran, teilen sich aber dieselben
  Limits.
- *Beenden* beginnt keinen neuen Teil, begonnene laufen aber fertig und kosten weiter Geld.
  *Sofort stoppen* gibt auch sie auf: Wartende Batches werden zurückgenommen und kosten nur etwas,
  wenn das Modell schon daran arbeitet. Fertige Teile werden in beiden Fällen zum Ergebnis.
- *Fortsetzen* erscheint nach einem Review, das vor seinem letzten Teil endete. Es prüft nur die
  übrigen Teile, im selben Commit, und zeigt zuerst deren Kosten. Das Ergebnis enthält alle Teile und
  kommt in dasselbe Issue. Neue Befunde, die Sicherheitslücken sein könnten, bekommen einen weiteren
  privaten Entwurf, weil du den ersten geändert haben könntest. Für neuere Commits beginne von vorn.
- Daten, erzeugte Dateien, Zeichnungen und Dateien über 400 kB bleiben außen vor.
- Mit den zusätzlichen Regeln für `kicad` zählen Schaltpläne und Platinen mit der Größe ihrer
  Beschreibung in Worten. So werden auch größere geprüft.

In Repositories, in denen der Dienst schreibt, wird das Ergebnis ein **Issue**. In einem öffentlichen
Repository kann es jeder lesen. Befunde, die Sicherheitslücken sein könnten, stehen darum nicht
darin: Das Issue sagt nur, dass es welche gibt. Im Zweifel zählt ein Befund dazu. Sie kommen in
einen privaten Entwurf unter *Security*, *Advisories*, den nur Administratoren des Repositorys
und von ihnen hinzugefügte Personen lesen. Dafür braucht die App *Repository security advisories:
Read and write*. Ohne dieses Recht und in privaten Repositories, für die GitHub solche Entwürfe
nicht anbietet, stehen diese Befunde nur auf der Webseite.

Ergänzt du das Recht später, bestätige es auch für die Installation. Danach schreibt
`docker compose exec service /program publish AUFTRAG` den Entwurf und bringt das Issue auf den
neuen Stand. Die Nummer des Auftrags steht in der Adresse seiner Seite.

### Zusätzliche Regeln für Hardware, eingebettete Systeme und Fahrzeuge

Diese Regeln sind als Vorgabe ausgeschaltet. Wähle die aus, die zum Repository passen:

```yaml
rules: [openssf, kicad, vhdl]
```

Deine Liste ersetzt die Vorgabe `[openssf]`, siehe [Kriterien der OpenSSF](#kriterien-der-openssf).

| Name | Regeln für | Zusätzlich |
| --- | --- | --- |
| `kicad` | Schaltungen, Platinen und Stücklisten in KiCad ab Version 6 | das Modell bekommt Schaltpläne und Platinen in Worten beschrieben |
| `vhdl` | Taktübergänge, Resets, Latches, Bitbreiten, Zustandsautomaten, Testbenches | Syntaxprüfung mit GHDL |
| `embedded` | Interrupts, DMA, Watchdog, Flash, Updates, alle Controller | |
| `freertos` | API in Interrupts, Prioritäten, Mutexe, Stack, auch ESP-IDF | |
| `arduino` | `millis()`, Interrupts, `int` mit 16 Bit, Pins | cppcheck liest auch `.ino`-Dateien |
| `automotive` | Signale, Überwachung von Botschaften, Bus-Off, Diagnose, Sicherheit | |

Sie lassen sich kombinieren, zum Beispiel `[embedded, freertos, automotive]`. `freertos`
und `arduino` schalten `embedded` nicht mit ein. Jeder Name macht jedes Review etwas
teurer, `kicad` und `vhdl` nur, wenn der Pull Request solche Dateien ändert.

- **KiCad:** Der Diff einer Platine besteht vor allem aus Koordinaten. Der Dienst
  vergleicht deshalb beide Stände selbst und sagt dem Modell, welche Bauteile,
  Verbindungen, Leiterbahnen und Kupferflächen sich geändert haben. Verbindungen eines
  Schaltplans ermittelt er je Blatt, Busse löst er nicht auf. Das ersetzt ERC und DRC von
  KiCad nicht. Dateien im alten Format von KiCad 5 bleiben im Diff. Als geprüfte Zeilen
  zählen die Zeilen dieser Beschreibung.
- **VHDL:** GHDL liest die Dateien nur. Es übersetzt sie nicht und bemängelt keine
  Packages, die es nicht kennt.
- **Automotive:** Die Regeln sind kein Nachweis für ISO 26262, MISRA oder eine
  UN-Regelung.

### Zusätzliche Regeln für geschriebene Anforderungen

Vier weitere Namen in `rules` prüfen, wie Anforderungen formuliert sind. Jeder hat seinen eigenen
Schalter, alle sind als Vorgabe ausgeschaltet. Zum Ausschalten löschst du den Namen aus der Liste:

```yaml
rules: [openssf, ears, incose]
```

| Name | Regeln für |
| --- | --- |
| `ears` | Satzmuster mit While, When, Where, If/then und fehlende Anforderungen für unerwünschte Fälle |
| `sophist` | was in der Sprache verloren geht: versteckte Akteure und Prozesse, Verallgemeinerungen, offene Bedingungen; Satzschablone |
| `incose` | Merkmale und Regeln aus dem INCOSE Guide to Writing Requirements, Version 4, mit deren Nummern |
| `iso29148` | Eigenschaften einer Anforderung und einer Menge, Formulierung, Attribute und Verknüpfungen nach ISO/IEC/IEEE 29148:2018 |

- Sie lesen Anforderungen in jeder Sprache, in StrictDoc, ReqIF, Doorstop, Sphinx-Needs, Markdown,
  reStructuredText, AsciiDoc, LaTeX, Text- und YAML-Dateien. Andere Änderungen werden nicht teurer.
- Nur Anforderungen zählen, die der Pull Request ergänzt oder umschreibt. Satzschablone,
  Verbindlichkeitswörter und Glossar des Projekts gehen den Regelwerken vor.
- Eine schwache Formulierung hat die Schwere low und blockiert nicht. Zwei Lesarten mit spürbar
  anderem Verhalten, Widersprüche und nicht prüfbare Anforderungen sind medium. High ist nur eine
  Formulierung, die Menschen, Geräte oder Daten gefährdet.
- Die Regelwerke überschneiden sich. Für die meisten Projekte reichen ein oder zwei, und jedes
  kostet etwas mehr.
- Die Regeln sind eine Auswahl in eigenen Worten. Sie sind kein Nachweis, dass die Norm oder der
  Leitfaden erfüllt ist.

### Kriterien der OpenSSF

Der Name `openssf` in `rules` achtet auf einen Teil der Kriterien aus dem
[OpenSSF Scorecard](https://github.com/ossf/scorecard/blob/main/docs/checks.md) und der
[Security Baseline](https://github.com/ossf/security-baseline). Als einziges Regelwerk ist
er ab Werk eingeschaltet. Eine Liste in der `.clawdigger.yml` ersetzt die der Installation. Nenne `openssf` dort also
mit, wenn du andere Regeln einschaltest, oder lass es weg, um es auszuschalten:

```yaml
rules: [openssf, kicad]     # beide
# rules: []                 # keine zusätzlichen Regeln
```

**Im Pull Request** zählt nur, was schlechter wird. Was vorher schon fehlte, ist kein Befund. Diese
Prüfungen kommen ohne das Modell aus:

| Regel | Bedeutung | Schwere |
| --- | --- | --- |
| `binaries` | neues kompiliertes Programm, etwa `.exe`, `.so`, `.jar` oder `.pyc` | medium |
| `sast` | die letzte Sicherheitsanalyse des Codes ist aus den Workflows verschwunden oder abgeschaltet | medium |
| `signing` | die Workflows veröffentlichen weiter Releases, signieren sie aber nicht mehr | medium |
| `security-policy` | `SECURITY.md` ist weg | low |
| `license` | die Lizenzdatei ist weg | low |
| `contributing` | `CONTRIBUTING.md` ist weg | low |
| `updates` | die Einstellungen von Dependabot oder Renovate sind weg | low |
| `fuzzing` | das Fuzzing ist weg | low |

Das Modell bekommt außerdem Regeln für alles, was Urteil braucht, etwa eine Analyse, die weniger
Sprachen abdeckt als vorher, oder eine Action, die nicht mehr per Hash festgelegt ist. Reviews von Änderungen an
YAML-, JSON-, TOML-, Markdown- und Textdateien und an Dateien ohne Endung werden dadurch etwas teurer.

**Beim Review eines ganzen Repositorys** zeigt eine Tabelle zu jedem Kriterium, ob es erfüllt ist, fehlt
oder aus den Dateien nicht erkennbar ist. Sie steht im Issue und auf der Webseite, ist kein Befund und blockiert nichts.

- Der Dienst liest nur die Dateien. Der Schutz von Branches, CodeQL im Default Setup und OSS-Fuzz
  stehen woanders, ebenso eine Sicherheitsrichtlinie für das ganze Konto.
- Verbreitete Werkzeuge erkennt er an ihrem Namen in den Workflows. Ein seltenes kann ihm entgehen.
- Gefährliche Workflows, Rechte von Tokens, nicht festgelegte Abhängigkeiten und bekannte
  Sicherheitslücken stehen nicht in der Tabelle. Die ersten drei prüft jedes Review auch ohne diese
  Einstellung, bekannte Sicherheitslücken nur [für Rust](../README_de.md#statische-prüfer).
- Dateien, die `ignore` nennt, zählen nicht als kompilierte Programme, zum Beispiel `ignore: ["tests/data/**"]`.
  `gradle-wrapper.jar` ist in Ordnung, wenn ein Workflow sie mit einer Action von Gradle prüft.
- Die Tabelle ist nicht der Score des Scorecard und kein Nachweis für die Baseline oder das Best Practices Badge.

### Anforderungen in StrictDoc

Ändert ein Pull Request Dateien mit der Endung `.sdoc` oder Code mit
`@relation(UID, scope=...)`, prüft der Dienst den Baum der Anforderungen selbst, ohne
Modell. Er meldet nur, was der Pull Request verursacht:

| Regel | Bedeutung | Schwere |
| --- | --- | --- |
| `syntax` | Dokument nicht lesbar (nur grobe Fehler) | medium |
| `duplicate-uid` | UID doppelt | medium |
| `missing-target` | Parent oder Child gibt es nicht | medium |
| `cycle` | Kreis im Baum | medium |
| `without-parent` | neue Anforderung ohne Parent | low, mit `need_parent` medium |
| `lost-parent` | Parent entfernt | low |
| `without-code` | letzter `@relation`-Verweis im Code entfernt | low |
| `unknown-requirement` | Code nennt eine Anforderung, die es nicht gibt | low |

Ohne `need_parent` gilt: Haben alle anderen Anforderungen eines Dokuments einen Parent,
braucht die neue auch einen. Mit `need_parent: []` entfällt die Prüfung auf Parents.
Das Modell bekommt außerdem zu jeder geänderten Anforderung Parents, Kinder und Stellen
im Code und prüft, ob sie inhaltlich zusammenpassen. `strictdoc_config.py` wird nie
ausgeführt. Der Dienst liest daraus nur, welche Dokumente zum Projekt gehören, und zwar
im Stand vor der Änderung.

#### Status von Anforderungen

Eingeschaltet prüft das Review auch, ob der Status einer Anforderung zur Änderung passt:

```yaml
requirements:
  status:
    enabled: true
    proposed: [Proposed, Draft]           # noch nicht freigegeben
    agreed: [Agreed, Approved, Accepted]  # freigegeben, aber nicht fertig
    implemented: [Implemented]
    verified: [Verified]
```

Die Listen sind die Vorgaben. Sie sagen, wie dein Projekt die vier Stufen nennt. Groß- und
Kleinschreibung ist egal, und eine weggelassene Liste behält ihre Vorgabe. `verified: []` heißt, dass es
diesen Status bei dir nicht gibt. Eine Anforderung mit einem Status, der in keiner Liste steht, wird nicht
beurteilt.

| Was | Gefunden von | Schwere |
| --- | --- | --- |
| Die Änderung ergänzt Code mit `@relation` für eine Anforderung, die noch vorgeschlagen ist (`unapproved`) | feste Prüfung | medium |
| Die Änderung setzt eine vorgeschlagene Anforderung um, ohne sie zu nennen | Modell | low |
| Eine Anforderung ist jetzt umgesetzt oder nachgewiesen, aber ihr Status sagt das nicht | Modell | low |
| Die Änderung hebt einen Status zu weit an, oder eine Anforderung ist nicht mehr erfüllt | Modell | low |

- `medium` hält das Urteil offen, bis jemand die Anforderung freigibt oder den Befund beantwortet. Hebt der
  Pull Request den Status selbst auf freigegeben oder höher, kommt keine Meldung, denn wer ihn mergt, entscheidet darüber.
- Nur was der Pull Request verursacht, zählt. Hat Code eine vorgeschlagene Anforderung schon vorher genannt,
  wird das nicht gemeldet. Nach einer neuen UID erkennt der Dienst eine Anforderung an ihrer `MID`, sonst am
  Titel. Ein Review des ganzen Repositorys meldet allen Code für vorgeschlagene Anforderungen.
- Der Dienst ändert nie selbst einen Status.
- Das Modell bekommt den Status der berührten Anforderungen und eine Liste von bis zu 100, die vorgeschlagen
  oder freigegeben sind. Dadurch wird jedes Review etwas teurer, auch wenn es keine Anforderung berührt.

#### Scope von @relation-Markern

Eingeschaltet prüft das Review auch, ob die Marker, die Code mit Anforderungen verbinden, die
kleinste sinnvolle Einheit abdecken, meist eine Funktion:

```yaml
requirements:
  scope:
    enabled: true
    max_uids: 3        # an einer Funktion oder für eine ganze Datei
    max_places: 5      # Codestellen für eine Anforderung, ohne Tests
    long_function: 40  # Zeilen
    min_block: 5       # Zeilen
    min_share: 80      # Prozent
```

Die Zahlen sind die Vorgaben. Sie sind Erfahrungswerte und keine Norm. Eine weggelassene Zahl behält ihre Vorgabe.

| Was | Gefunden von |
| --- | --- |
| Eine Datei nennt mit `scope=file` mehr als `max_uids` Anforderungen (`scope-file`) | feste Prüfung |
| Eine Funktion, eine Klasse oder ein Block nennt mehr als `max_uids` Anforderungen (`scope-many`) | feste Prüfung |
| Eine Anforderung hat mehr als `max_places` Stellen im Code (`scope-places`) | feste Prüfung |
| Ein Marker deckt eine einzelne Zeile in einer Funktion ab (`scope-line`) | feste Prüfung, nur Python |
| Ein Marker deckt einen Block in einer Funktion ab, die nicht länger als `long_function` ist (`scope-block`) | feste Prüfung, nur Python |
| Ein Marker deckt in einer längeren Funktion einen Block mit weniger als `min_block` Zeilen ab (`scope-small-block`) | feste Prüfung, nur Python |
| Weniger als die Hälfte einer Funktion über `long_function` Zeilen dient der Anforderung | Modell |
| Weniger als `min_share` der Funktionen einer Klasse oder Datei dienen der Anforderung | Modell |

- Jeder Befund hat die Schwere low und hält das Urteil nicht auf.
- Nur was der Pull Request verschlechtert, zählt. Ein Review des ganzen Repositorys meldet alles.
- Außerhalb von Funktionen sind Zeilen und Blöcke immer in Ordnung, etwa für Konstanten oder in Workflows.
- In anderen Sprachen als Python und in Dateien über 400 kB bekommt das Modell keine Größen und beurteilt nur, was offensichtlich ist.
- Es kostet nur etwas, wenn die Änderung einen Marker ergänzt oder ändert.

## Gut zu wissen

- **Dein Code geht an Anthropic:** die Änderungen und die Dateien, die das Modell liest.
- **Limits:** Ist ein Fenster von 5 Stunden, einer Woche oder einem Monat verbraucht,
  warten Reviews. Ein begonnenes Review läuft immer zu Ende, ein Fenster kann also
  etwas überschritten werden.
- **Batch API:** Automatische Reviews für Externe laufen in der Vorgabe über die
  Batch API zum halben Preis. Jeder Schritt des Modells ist ein eigener Batch, meist
  unter einer Stunde, höchstens 24. Ein Review dauert so mehrere Stunden. Nach einem
  Tag läuft der Rest ohne Batch weiter. `batch` nimmt `maintainers`, `collaborators`
  und `outside`, `batch: []` schaltet ab. `/program review` wartet nie auf Batches
  und holt auch ein laufendes Review aus ihnen heraus. Beim [ganzen
  Repository](#review-eines-ganzen-repositorys) wählst du sie beim Start. Anthropic speichert Anfragen
  und Antworten von Batches 29 Tage.
- **Liste bekannter Lücken:** Ändert ein Pull Request eine `Cargo.lock` oder hat ein ganzes
  Repository eine, fragt der Dienst bei `codeload.github.com` nach der Liste von [RustSec](https://rustsec.org) (0,7 MB).
  GitHub schickt sie nur, wenn sie sich geändert hat, und erfährt nichts über dein Repository. Gemeldet werden Pakete
  von crates.io, die der Pull Request hinzufügt oder aktualisiert, bei einem ganzen Repository alle. Antwortet
  GitHub nicht, gilt die letzte Kopie, und die Tabelle der Prüfer nennt deren Tag. Pakete, die nur niemand mehr pflegt, werden nicht gemeldet.
  Auch ein Pull Request, der nur die `Cargo.lock` ändert, wird verglichen, ohne Modell und ohne Kosten.
  Ein Review bekommt er nur, wenn es etwas zu melden gibt.
  Die Liste liegt im Volume `lists`, das für jedes Werkzeug, das eine braucht, einen Ordner hat. Die Container
  der Reviews können es nur lesen.
- **Eigene Container:** Ein Review liest Dateien von Fremden, ebenso die statischen Prüfer. Darum laufen beide in
  einem Container ohne Netz, Schlüssel und Daten. Ein Review fragt den Dienst nach jeder Datei und jeder Antwort des
  Modells. Die Prüfer arbeiten in `checkers`, getrennt von den Reviews. Nach jedem Review und jedem Prüfer werden alle
  Programme beendet und die Ordner geleert.
- **Neustart:** Ein unterbrochenes Review läuft mit den Antworten weiter, die es schon hat.
- **Update:** `docker compose pull && docker compose up -d`. Um auf einer Version zu
  bleiben, schreibst du `CLAWDIGGER_VERSION=1.2.3` in die Datei `.env`. Hat deine `compose.yml` noch keinen
  Container `engine-1`, siehe [Update von einer früheren Version](#update-von-einer-früheren-version).
- **Backup:** Alles liegt im Volume `data`, in der Datei `coordinator.sqlite3`. Führe vor dem Kopieren
  `docker compose stop service` aus, denn die neuesten Änderungen können bis dahin noch in einer zweiten Datei stehen.
  Die Kopien der Repositories im Volume `mirrors` holt der Dienst bei Bedarf neu.
- **Lizenzen im Image:** Das Image von `engine-1` bis `engine-4` und `checkers` enthält shellcheck, hadolint und cppcheck unter der
  GPL, Version 3, und GHDL unter Version 2 oder später. Es sind eigene Programme, die das Review startet.

## Update von einer früheren Version

Dieser Abschnitt ist für dich, wenn deine `compose.yml` noch keinen Container `engine-1` hat. Die neue Version hat andere Container
und eine eigene Datenbank, darum braucht sie einmal die neue `compose.yml`.

**Vorher:** Die Webseite zeigt die Version, die gerade läuft. Es muss 0.43.0 oder neuer sein. Ist sie älter, nimm zuerst die
[`compose.yml` von 0.52.2](https://github.com/the78mole/ClawDiggerTunnelVision/blob/v0.52.2/deploy/compose.yml), schreibe
`CLAWDIGGER_VERSION=0.52.2` in `.env` und starte diese Version einmal.

Ist die GitHub App in mehreren Konten installiert, nenne sie zuerst unter [`github.accounts`](#mehrere-konten). Sonst
bleiben deren Repositories außen vor.

**Update:** Hast du `compose.yml` geändert, mach dasselbe in der neuen. Steht `CLAWDIGGER_VERSION` in `.env`, lösche die Zeile
oder trage die neue Version ein.

```sh
cp compose.yml compose.old.yml    # für den Weg zurück
curl -fsSLO https://raw.githubusercontent.com/the78mole/ClawDiggerTunnelVision/main/deploy/compose.yml
docker compose pull
docker compose up -d --remove-orphans
docker compose logs -f service
```

Bei einer Installation [aus dem Quelltext](#aus-dem-quelltext) notiere den jetzigen Commit mit `git rev-parse HEAD`. Danach reichen
`git pull` und `deploy/install.sh`.

**Was übernommen wird:** Beim ersten Start übernimmt der Dienst alle Reviews, die Kosten und was du auf der Webseite gewählt
hast, etwa aktive und pausierte Repositories. Auch die gemerkten Nummern von Konten kommen mit. Die Limits laufen weiter, wo sie waren. Das Log nennt die Zahl der Aufträge
und die Dollar. Antwortet GitHub nicht, versucht der Dienst es jede Minute wieder und beginnt vorher nichts anderes.

- Ein Review eines Pull Requests, das wartete oder lief, beginnt von vorn.
- Ein Review eines ganzen Repositorys, das nicht fertig war, musst du neu anfordern.
- Repositories, die die GitHub App nicht mehr erreicht, fallen weg, auch ihre Kosten. Das Log nennt sie.

**Was du tun musst:**

- **Anmeldung:** Alle melden sich auf der Webseite neu an. Ohne `web.sign_in` oder `open_to_everyone: true` in `clawdigger.yml`
  startet die Seite nicht, siehe [Webseite](#webseite).
- **Token:** Lege sie auf der Webseite neu an und trage sie in deine Programme ein.
- **Befehle:** Im Container `service` beginnen sie jetzt mit `/program` statt `clawdigger`, und Optionen haben nur einen Strich,
  siehe [Starten](#3-starten).

Sonst muss sich in `clawdigger.yml` nichts ändern. Die Zeile `checkers` ist nicht mehr nötig, aber der Weg zurück braucht sie.

**Der Weg zurück:** Der Dienst liest die frühere Datenbank, `clawdigger.sqlite3` im Volume `data`, nur und ändert sie nie. Du kannst die
frühere Version also wieder starten:

```sh
cp compose.old.yml compose.yml    # und die frühere CLAWDIGGER_VERSION in .env, falls dort eine stand
docker compose up -d --remove-orphans
```

Aus dem Quelltext: `git checkout COMMIT` mit dem notierten Commit, dann `deploy/install.sh`. Was dazwischen passiert ist, fehlt dort,
und Kosten aus dieser Zeit zählen nicht für ihre Limits. Übernommen wird nur einmal: Machst du das Update später noch einmal, arbeitet der
Dienst mit seiner eigenen Datenbank weiter, ohne das, was die frühere Version inzwischen getan hat.

**Aufräumen:** Bist du sicher, dass du nicht zurückwillst, kannst du löschen, was niemand mehr benutzt. Gibt es eines der Volumes nicht,
sagt Docker das und löscht das andere.

```sh
docker volume rm clawdigger_tokens clawdigger_actions
docker compose exec service sh -c 'rm -rf /data/repositories /data/clawdigger.sqlite3*'
```
