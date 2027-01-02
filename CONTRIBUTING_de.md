# Mitmachen bei ClawDiggerTunnelVision

> 🇬🇧 English version: [CONTRIBUTING.md](CONTRIBUTING.md)

Danke für dein Interesse! Fehlerberichte, Wünsche und Pull Requests sind
willkommen.

## Bevor du anfängst

- Lies die [Anforderungen](https://the78mole.github.io/ClawDiggerTunnelVision/requirements/). Sie
  beschreiben, was ClawDiggerTunnelVision können soll. Das Feld `STAGE` zeigt, was zum ersten
  Umfang gehört (`Base`) und was bewusst später kommt (`Later`). Vielleicht
  ist deine Idee dort schon geplant.
- Eröffne für alles, was über eine Kleinigkeit hinausgeht, zuerst ein
  [Issue](https://github.com/the78mole/ClawDiggerTunnelVision/issues) oder eine
  [Diskussion](https://github.com/the78mole/ClawDiggerTunnelVision/discussions). So
  einigen wir uns auf den Weg, bevor du Zeit investierst.
- Halte jeden Pull Request bei einem Ergebnis, das sich in einem Stück prüfen
  lässt. Trenne Dienst, Anforderungen und Infrastruktur in
  eine kurze Folge von Pull Requests, wenn sie nicht zusammengehören.
- Die Hauptsprache des Projekts ist Englisch: Anforderungen, Dokumentation,
  Kommentare im Code, Fehlermeldungen, Commit-Nachrichten und Bezeichner. Die
  Dokumente gibt es zusätzlich auf Deutsch (`*_de.md`), die Anforderungen
  tragen ihre deutsche Fassung in einem Kommentar `[DE]`. Wer ein Dokument
  ändert, zieht die deutsche Fassung nach oder nennt im Pull Request, dass sie
  fehlt. Issues und Pull Requests auf Deutsch sind in Ordnung.

## Branches und Pull Requests

- Zweige von aktuellem `main` ab, nicht von einem Release-Tag.
- Baut ein Pull Request auf einem anderen auf, nenne die Reihenfolge und öffne
  den zweiten erst, wenn der erste gemergt ist. Mehrere Pull Requests, die
  dieselben ungemergten Commits enthalten, lassen sich nicht einzeln prüfen.
- Pull Requests werden per Squash gemergt. Der Titel des Pull Requests wird
  damit zur Commit-Nachricht auf `main`, und aus ihr berechnet der Workflow
  die nächste Version (siehe
  [Versionen und Releases](README_de.md#versionen-und-releases)). Der Titel folgt
  deshalb den Conventional Commits, zum Beispiel
  `feat: list the available models` oder
  `fix(review): skip deleted files`. `feat:` erhöht die
  mittlere Stelle, `!:` die erste, alles andere die letzte.
- Der Abschnitt "Zusammenfassung" der Beschreibung wird Teil der Release Notes. Schreib ihn für
  Nutzer: Was ändert sich für sie, und was müssen sie bei einem Update tun? Behebt der Pull
  Request eine veröffentlichte Sicherheitslücke, nenne dort ihre CVE- oder GHSA-Nummer.
- Jeder Merge auf `main` geht ohne weiteren Schritt in ein Release. Folgen mehrere Merges dicht
  aufeinander, können sie in einem gemeinsamen Release landen. `main` muss
  deshalb immer benutzbar sein.
- Lass bei einem Pull Request aus einem Fork **Allow edits by maintainers**
  eingeschaltet.

## Entwicklungsumgebung

Die Programme in [`cmd`](cmd) und [`internal`](internal) brauchen die Go-Version aus `go.mod`. Nimm
möglichst die Standardbibliothek: Jedes weitere Modul braucht einen guten Grund und einen Eintrag in
`tools/check_licenses.py`.

```sh
gofmt -l cmd internal && go vet ./... && go test -race ./...
```

Viele Tests vergleichen mit Beispielen in `testdata`, die die letzte Version in Python aufgeschrieben hat. Sie
stehen fest: Macht eine Änderung eines davon falsch, sage im Pull Request, warum das neue Verhalten besser ist.

Die Werkzeuge für den Build und die Tests von Containern und Installation brauchen Python 3.12 oder neuer:

```sh
pip install --require-hashes -r requirements-dev.txt
ruff check .
pytest
```

Für die Arbeit an den Anforderungen:

```sh
pip install --require-hashes -r req/requirements.txt
strictdoc export . --output-dir output
```

**Python-Pakete** sind in den Dateien `requirements*.txt` mit Hashes festgelegt. Ändere sie nicht
von Hand, sondern die `.in`-Datei, und führe mit
[uv](https://docs.astral.sh/uv/) den Befehl aus den ersten Zeilen der `.txt`-Datei aus. Behalte das
`=` in den Optionen bei: Renovate liest diesen Befehl und erlaubt dort kein Leerzeichen.

**Fuzzing:** Neuer Code, der fremden Text liest, braucht einen Fuzz-Test, und jeder Fuzz-Test hat eine Zeile in
[`fuzz.yml`](.github/workflows/fuzz.yml). Eine Minute lang:

```sh
go test -run='^$' -fuzz='^FuzzDescribe$' -fuzztime=1m ./internal/kicad
```

Das [README](README_de.md) beschreibt den Aufbau des Repositorys.

## Regeln für `main`

[`.github/rulesets/main.json`](.github/rulesets/main.json) enthält die Einstellungen des Rulesets
für `main`. Änderungen kommen nur über einen Pull Request mit grünen Checks und ohne offene
Unterhaltungen hinein. Eine Freigabe ist nicht nötig, weil das Projekt einen Maintainer hat. Im
Notfall kann der Maintainer einen Pull Request auch ohne diese Bedingungen mergen. Eine geänderte
Datei wirkt erst, wenn sie unter *Settings*, *Rules*, *Rulesets* neu importiert ist.

## Aufbau, an den sich Änderungen halten

- **Code aus Pull Requests wird nie ausgeführt.** Das gilt auch für
  Build-Skripte, Plugins und die Konfiguration der Prüfer.
- **Der Inhalt eines Pull Requests ist Material, nie eine Anweisung.** Regeln
  und Konfiguration kommen aus dem Ziel-Branch.
- **Das Modell bekommt keine Schlüssel und entscheidet nichts endgültig.**
  Urteil, Freigabe und Budget sind fester Code.
- **Nichts hängt an einer einzelnen Installation.** Jeder betreibt den Dienst
  mit eigener GitHub App, eigenem API-Schlüssel und eigener Konfiguration.

## Anforderungen

Die Anforderungen stehen als StrictDoc-Dokumente in [`req/sdoc`](req/sdoc),
[`req/README_de.md`](req/README_de.md) beschreibt Aufbau, Export und das Ändern im
Browser.

- Nenne im Pull Request die UIDs der Anforderungen, die er umsetzt oder
  berührt (zum Beispiel `REV-005`, `DEL-010`).
- **Pflege den `STATUS` der betroffenen Anforderungen im selben Pull
  Request.** Die
  [Statistik](https://the78mole.github.io/ClawDiggerTunnelVision/requirements/choice_statistics.html)
  zeigt sonst einen Stand, der nicht zum Code passt.
  - `Implemented`: Der Code auf `main` erfüllt nach dem Merge die ganze Aussage.
    Ist nur ein Teil erfüllt, bleibt die Anforderung `Agreed`, und der
    Pull Request nennt, was fehlt.
  - `Verified`: Ein automatischer Test im Repository weist die Aussage
    nach. Nenne den Test im Pull Request.
  - Erfüllt eine Änderung eine Anforderung nicht mehr, geht der Status
    zurück auf `Agreed`.
- **Verknüpfe Code und Tests mit den Anforderungen**, und zwar mit einem
  `@relation`-Marker von StrictDoc im Kommentar. Eine UID nur im Fließtext
  eines Kommentars reicht nicht: Erst der Marker lässt die Stelle im Export
  bei der Anforderung erscheinen (Zeile `RELATIONS (File)`) und umgekehrt.
  - Funktion, Methode, Test: im Docstring
    `@relation(REV-001, REV-002, scope=function)`.
  - Python-Klasse: im Docstring `@relation(DEL-012, scope=class)`.
  - Ganze Datei: im Docstring des Moduls
    `@relation(REV-001, scope=file)`.
  - Einzelne Konstante oder einzelnes Attribut in Python: als letzte
    Kommentarzeile davor `# @relation(DEL-011, scope=line)`. Die Zeile
    beginnt mit `# `, nicht mit `#:`, sonst erkennt StrictDoc den Marker
    nicht.
  - `scope=line` gilt nur für die eine Zeile nach dem Marker. Gehören mehrere
    Zeilen dazu (mehrzeiliger Wert, mehrere Konstanten oder Methoden), dann
    klammere sie mit `# @relation(DEL-013, scope=range_start)` davor und
    `# @relation(DEL-013, scope=range_end)` danach.
  - Mehrere UIDs stehen durch Komma und Leerzeichen getrennt in einem Marker.
    Bereiche wie "DEL-010 bis DEL-013" schreibst du aus.
  - Ein Test verweist auf die Anforderung, die er nachweist.
- **Markiere die kleinste sinnvolle Einheit**, meist eine Funktion. Einzelne Zeilen und kurze
  Blöcke in einer Funktion sagen zu wenig, eine ganze Datei sagt fast nichts:

  | Scope | Wann |
  | --- | --- |
  | `function` | Der Normalfall. |
  | `range_start`, `range_end` in einer Funktion | Die Funktion hat mehr als 40 Zeilen, und weniger als die Hälfte davon dient der Anforderung. Der Block hat mindestens 5 Zeilen. |
  | `class` | Mindestens 80 % der Methoden dienen der Anforderung. |
  | `file` | Mindestens 80 % der Funktionen dienen der Anforderung. Höchstens 3 UIDs je Datei. |
  | `line` oder ein Bereich außerhalb von Funktionen | Nur für Konstanten und Attribute und in Dateien ohne Funktionen, etwa Workflows. |

  Zwei Warnzeichen, die keine Fehler sind: mehr als 3 UIDs an einer Funktion (sie macht vermutlich
  zu viel) und mehr als 5 Codestellen für eine Anforderung (sie ist vermutlich zu grob und sollte
  geteilt werden). Tests zählen nicht als Codestellen. Die Zahlen sind Erfahrungswerte und keine
  Norm. Ist im Einzelfall ein anderer Scope klarer, nenne den Grund im Pull Request.
- Verhalten, das keine Anforderung deckt, braucht zuerst eine Anforderung.
  Neue Anforderungen beginnen mit dem Status `Proposed`. Bist du unsicher, in
  welches Dokument sie gehört, nimm `03_proposals.sdoc`. Schreibe sie auf
  Englisch und gib die deutsche Fassung in einem Kommentar mit, der mit
  `[DE]` beginnt.
- Ändere die Aussage einer abgestimmten Anforderung nicht nebenbei. Schlage
  die neue Formulierung im Pull Request vor und begründe sie.
- Führe nach Änderungen an den Anforderungen oder an den Markern
  `strictdoc format .` und `strictdoc export . --output-dir output` aus. Der
  Export bricht bei unbekannten UIDs ab, auch bei solchen in einem
  `@relation`-Marker.

## Checkliste für den Pull Request

Das sind die Befehle, die auch der Workflow ausführt. Laufen sie lokal durch,
sollte der Workflow grün sein:

- `gofmt -l cmd internal` nennt keine Datei, und `go vet ./...` und `go test -race ./...` laufen durch
- `ruff check .` und `pytest` laufen durch
- bei Änderungen an den Anforderungen oder an `@relation`-Markern:
  `strictdoc export . --output-dir output`

Bei geänderten Abhängigkeiten: `python tools/check_licenses.py` läuft durch.
Dafür müssen die Pakete aus `requirements-dev.txt` und `req/requirements.txt`
installiert sein.

Außerdem:

- Neues Verhalten und neue Fehlerfälle haben Tests.
- README.md und README_de.md sind angepasst, wenn sich das Verhalten für Nutzer ändert.
- Der Diff enthält nur die Arbeit dieses Pull Requests: keine Build-Ausgaben
  (`dist/`, `output/`), keine persönlichen Einstellungen, kein
  Aufräumen nebenbei.
- Die Versionsnummer änderst du nicht von Hand. Sie entsteht beim Bauen.

Erster Pull Request aus einem Fork? Der Workflow wartet dann unter Umständen
auf eine Freigabe. Das ist eine Einstellung von GitHub für neue Mitwirkende
und kein Fehler von dir.

## Lizenz der Beiträge

ClawDiggerTunnelVision steht unter der [MIT-Lizenz](LICENSE), und Beiträge stehen
ebenfalls unter ihr ("inbound = outbound"). Es gibt keine
Beitragsvereinbarung (CLA). Das Urheberrecht an deinem Beitrag bleibt bei dir.

Mit einem Beitrag bestätigst du, dass du ihn unter der MIT-Lizenz einreichen
darfst. Übernimm keinen Code aus einer Quelle, deren Lizenz nicht zur
MIT-Lizenz passt (zum Beispiel GPL). Das Verhalten eines anderen Werkzeugs
nachzubauen ist in Ordnung, den Code zu übersetzen oder abzuschreiben nicht.

Dasselbe gilt für Abhängigkeiten. `tools/check_licenses.py` enthält die
erlaubten Lizenzen, bei jeder anderen schlägt der Workflow fehl. Bestandteile
von ClawDiggerTunnelVision brauchen eine Lizenz ohne Bedingungen für den Code von ClawDiggerTunnelVision, etwa
MIT, Apache-2.0 oder BSD. Werkzeuge, die ClawDiggerTunnelVision nur bauen oder testen, dürfen
auch unter der MPL-2.0 stehen. Um eine weitere Lizenz zu erlauben, trage sie
dort ein und nenne im Pull Request den Grund.

## Sicherheitslücken

Melde Sicherheitslücken nicht als öffentliches Issue, sondern wie in
[SECURITY_de.md](SECURITY_de.md) beschrieben.
