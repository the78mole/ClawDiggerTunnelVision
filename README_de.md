# ClawDiggerTunnelVision

> 🇬🇧 English version: [README.md](README.md)

<p align="center"><img src="docs/logo.png" alt="Logo von ClawDiggerTunnelVision: ein Maulwurf mit runder dunkler Brille schaut durch eine Lupe, auf deren Rand Käfer krabbeln" width="320"></p>

[![Build](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/build.yml/badge.svg?branch=main)](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/build.yml)
[![Release](https://img.shields.io/github/v/release/the78mole/ClawDiggerTunnelVision?label=release)](https://github.com/the78mole/ClawDiggerTunnelVision/releases/latest)
[![GitHub Pages](https://img.shields.io/github/deployments/the78mole/ClawDiggerTunnelVision/github-pages?label=pages)](https://the78mole.github.io/ClawDiggerTunnelVision/)
[![CodeQL](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/codeql.yml/badge.svg?branch=main)](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/the78mole/ClawDiggerTunnelVision/badge)](https://scorecard.dev/viewer/?uri=github.com/the78mole/ClawDiggerTunnelVision)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/19100/badge)](https://www.bestpractices.dev/projects/19100)
[![OpenSSF Baseline](https://www.bestpractices.dev/projects/19100/baseline)](https://www.bestpractices.dev/projects/19100/baseline-1)
[![License: MIT](https://img.shields.io/github/license/the78mole/ClawDiggerTunnelVision)](LICENSE)
[![Renovate](https://img.shields.io/badge/renovate-enabled-brightgreen.svg)](https://renovatebot.com)

Selbst gehosteter Dienst, der GitHub-Pull-Requests mit der Claude API und
statischer Open-Source-Code-Analyse reviewt. Er schreibt einen Reviewer's
Guide, Kommentare an den Zeilen und einen Check-Run mit dem Ergebnis. Jeder kann
ihn selbst betreiben, mit eigener GitHub App und eigenem API-Schlüssel.

**Stand:** Der Dienst ist im Einsatz und noch jung. Er prüft neue Pull Requests und jeden
späteren Push, beantwortet Befehle und schreibt in die Repositories, die du nennst. Die Einrichtung
beschreibt die [Installationsanleitung](docs/installation_de.md). Für eine einzelne
Änderung auf dem eigenen Rechner gibt es den [Trockenlauf](#trockenlauf). Einiges
[fehlt noch](#was-noch-fehlt).

## Wie es aussieht

Ein Befund im Pull Request, hier aus [#58](https://github.com/the78mole/ClawDiggerTunnelVision/pull/58)
dieses Repositorys: die Zeile, der Schweregrad, die Begründung und nach dem nächsten Push der Vermerk, dass er behoben ist.

<p align="center"><img src="docs/screenshots/pr-conversation.png" alt="Unterhaltung an einer Zeile eines Pull Requests: ClawDigger meldet einen mittleren Befund und vermerkt ihn später als behoben mit einem Commit, darunter die Antwort des Autors" width="800"></p>

Die Übersicht der Webseite zeigt die Limits, die Warteschlange und die letzten Reviews. Die Zahlen und
die Repositories `example/…` sind Beispieldaten.

<p align="center"><img src="docs/screenshots/web-overview-de.png" alt="Webseite, Übersicht: verbrauchter Anteil der Limits für 5 Stunden, Woche und Monat, die Warteschlange mit einem Knopf zum sofortigen Start und die letzten Reviews mit Ergebnis, Zeilen und Kosten" width="800"></p>

<details><summary><b>Weitere Bilder:</b> Reviewer's Guide, Liste der Befunde, Verbrauch</summary>

Der Reviewer's Guide beschreibt die Änderung und nennt die Reihenfolge zum Lesen:

<p align="center"><img src="docs/screenshots/pr-guide.png" alt="Reviewer's Guide in einem Pull Request: Zusammenfassung der Änderung, das Ergebnis und die Teile in Lesereihenfolge mit ihren Dateien" width="800"></p>

Die Liste aller Befunde, die jedem Push folgt:

<p align="center"><img src="docs/screenshots/pr-findings.png" alt="Liste der Befunde eines Pull Requests mit Schweregrad, jeder als behoben mit Commit und Begründung vermerkt" width="800"></p>

Der Verbrauch auf der Webseite, mit Beispieldaten:

<p align="center"><img src="docs/screenshots/web-consumption-de.png" alt="Webseite, Verbrauch: Balkendiagramme mit den Kosten je Tag und je Repository, darunter Tokens und Kosten je Repository und Modell" width="800"></p>

</details>

## Was er kann

- **Echte Prüfer und Sprachmodell zusammen:** Der Dienst bringt statische
  Open-Source-Prüfer mit und wählt sie nach der Sprache der geänderten Dateien.
  Das Modell prüft jede Meldung im Code, bevor daraus ein Befund wird.
- **Drei Suchläufe:** Der erste vergleicht die Änderung mit ihrem Zweck, der
  zweite verfolgt Fehler, unbekannte Werte und Folgen an anderen Stellen, der
  dritte achtet nur auf Clean Code.
- **Zusätzliche Regeln für Fachgebiete:** KiCad, VHDL, eingebettete Systeme, FreeRTOS,
  Arduino und Automotive, dazu EARS, SOPHIST, INCOSE und ISO/IEC/IEEE 29148 für
  geschriebene Anforderungen. Sie sind ausgeschaltet, bis eine
  [Einstellung](docs/installation_de.md#zusätzliche-regeln-für-hardware-eingebettete-systeme-und-fahrzeuge) sie nennt.
- **Kriterien der OpenSSF:** Ein Pull Request bekommt einen Befund, wenn er einen Schutz entfernt,
  etwa die Sicherheitsrichtlinie oder das Signieren von Releases, oder ein kompiliertes Programm
  hinzufügt. Du kannst das ausschalten. Das Review eines ganzen Repositorys zeigt,
  [welche Kriterien fehlen](docs/installation_de.md#kriterien-der-openssf).
- **Anforderungen in StrictDoc:** Eine feste Prüfung ohne Modell findet doppelte
  UIDs, fehlende Parents, Kreise und Anforderungen, die kein Code mehr nennt.
  Das Modell bekommt den Baum um jede geänderte Anforderung. Auf
  [Wunsch](docs/installation_de.md#status-von-anforderungen) sagt das Review auch, wenn eine
  Änderung einen anderen Status nötig macht oder eine Anforderung umsetzt, die niemand freigegeben hat, und
  [ob die Verweise im Code](docs/installation_de.md#scope-von-relation-markern) genau genug sind.
- **Bekannte Lücken in Rust-Paketen:** Eine feste Prüfung ohne das Modell vergleicht eine
  geänderte `Cargo.lock` mit der aktuellen Liste von [RustSec](https://rustsec.org).
- **Wenige Fehlalarme:** Eine Gegenprüfung versucht, jeden Befund zu
  widerlegen, bevor er veröffentlicht wird.
- **Offene Regeln:** Die [Prüfregeln](internal/review/rules) liegen im Repository,
  jede mit Quelle. Sie umfassen auch Clean Code.
- **Reviews im Pull Request:** ein Guide, der die Änderung beschreibt, eine Liste der
  Befunde nach Schweregrad, ein Kommentar an jeder Zeile und der Zustand bei den
  Checks. Der Dienst blockiert nie einen Merge.
- **[Freigabe](docs/installation_de.md#pull-requests-freigeben), wenn du sie einschaltest:** Feste
  Regeln geben einen Pull Request frei, sobald jeder Befund erledigt ist und die Checks grün sind.
- **Review nach einem Push:** Nur der neue Teil wird noch einmal gelesen. Behobene
  Befunde werden vermerkt und ihre Unterhaltungen geschlossen, wenn die App das darf.
- **[Befehle](#befehle):** Ein Kommentar startet ein Review, ein tiefes Review oder
  einen neuen Guide.
- **Kontrollierte Kosten:** Limits für 5 Stunden, eine Woche und einen Monat. Ein
  begonnenes Review wird immer zu Ende geführt. Jeder Guide nennt Kosten, Tokens und
  Anzahl der geprüften Zeilen. Reviews für Externe nutzen als Vorgabe die Batch API
  zum halben Preis.
- **Modelle nach Wahl:** je ein Claude-Modell für Reviewer's Guide, Review und tiefes
  Review.
- **Eigene Regeln für Personen und Repositories:** Du legst fest, wessen Pull
  Requests geprüft werden und wer Befehle geben oder ein tiefes Review starten darf.
  Die Datei [`.clawdigger.yml`](docs/installation_de.md#einstellungen-im-repository)
  in einem Repository ändert dort die Vorgaben, und im Verzeichnis `.clawdigger` können
  [eigene Prüfregeln](docs/installation_de.md#eigene-regeln) liegen. [Alle Einstellungen mit ihren Vorgaben](internal/starter/clawdigger_default.yml).
- **Jede Sprache:** Reviews sind auf Englisch, außer die `.clawdigger.yml` des
  Repositorys nennt eine andere Sprache.
- **[Review eines ganzen Repositorys](docs/installation_de.md#review-eines-ganzen-repositorys):**
  Du startest es auf der Webseite, nachdem du die voraussichtlichen Kosten gesehen hast,
  auf Wunsch zu einer festen Uhrzeit und über die Batch API zum halben Preis. Das Ergebnis wird ein Issue. In einem öffentlichen Repository kommen mögliche
  Sicherheitslücken nur in einen privaten Entwurf.
- **Webseite für dein Netz:** Reviews, Warteschlange, Limits und Verbrauch, auch die Kosten
  je Repository. Dort aktivierst du die Repositories, in denen die GitHub App installiert ist, und kannst sie pausieren. Sie zeigt auch, ob es ein Update gibt. Die Seite ist
  [als Vorgabe aus](docs/installation_de.md#webseite), und braucht dann
  eine Anmeldung über GitHub oder mit Passwort.
- **[API und MCP-Server](docs/installation_de.md#api-und-mcp-server):** Programme und Sprachmodelle wie
  Claude lesen in deinem Netz Reviews, Befunde und Verbrauch und fordern Reviews in einem festen Budget an, jeweils mit eigenem Token. In der Vorgabe aus.
- **Sicher bei fremdem Code:** Code aus Pull Requests wird nie ausgeführt, und
  das Modell bekommt keine Schlüssel. Jedes Review läuft in einem Container ohne
  Netzwerk und Schlüssel.
- **Selbst gehostet:** Docker Compose auf arm64 und amd64, eine SQLite-Datei.
  Ein offener Port zum Internet ist nicht nötig.
  [Webhooks](docs/installation_de.md#webhooks) sind freiwillig und machen Befehle schneller.

### Befehle

Sie stehen am Anfang einer Zeile in der Unterhaltung eines Pull Requests. Als Vorgabe
dürfen das nur Maintainer. Der Bot heißt wie deine GitHub App.

| Befehl | Wirkung |
| --- | --- |
| `@clawdigger review` | prüft das Neue. Gab es noch kein Review oder keinen neuen Commit, liest es die ganze Änderung, zu vollen Kosten |
| `@clawdigger review deep` | liest die ganze Änderung noch einmal mit dem besseren Modell |
| `@clawdigger review force` | wie `review`, auch über die Limits hinaus |
| `@clawdigger guide` | schreibt den Reviewer's Guide neu |
| `@clawdigger resolve` | schließt alle offenen Unterhaltungen des Dienstes |
| `@clawdigger help` | nennt die Befehle |

Einzelheiten stehen in der [Installationsanleitung](docs/installation_de.md#befehle-im-pull-request).

### Was noch fehlt

- Modelle anderer Anbieter oder von einem eigenen Server, zum Beispiel vLLM.
- Eine Vorprüfung fremder Pull Requests mit einem günstigen Modell.
- Begründet abgelehnte Befunde merken.
- Ein Urteil, das auch die CI berücksichtigt.
- Die Prüfer opengrep und gitleaks.
- GitLab, sobald sich der Dienst auf GitHub bewährt hat.

Die [Anforderungen](https://the78mole.github.io/ClawDiggerTunnelVision/requirements/)
beschreiben das alles samt Stand.

### Statische Prüfer

opengrep und gitleaks sind geplant, die übrigen angebunden.

| Sprache oder Datei | Prüfer |
| --- | --- |
| Python | ruff, opengrep |
| TypeScript, JavaScript, Skripte in Vue, Svelte und Astro | oxlint, opengrep |
| HTML samt Skripten und Styles, CSS | biome |
| JSON, YAML, XML | nur Syntax, mit eigenen Parsern |
| Rust | ast-grep mit [eigenen Regeln](internal/analysers/rust.yml), opengrep |
| Go | ast-grep mit [eigenen Regeln](internal/analysers/go.yml), opengrep |
| C, C++ | cppcheck, opengrep |
| VHDL | nur Syntax, mit GHDL, wenn die Regeln `vhdl` eingeschaltet sind |
| Shell | shellcheck |
| zsh | nur Syntax, mit `zsh -n` |
| GitHub-Workflows | zizmor, actionlint mit shellcheck, eigene Prüfung auf arm64 per Emulation auf einem x86-Runner |
| Dockerfile | hadolint |
| Geheimnisse in allen Dateien | gitleaks |

Sie lesen den Code nur. Werkzeuge, die Code aus dem Repository ausführen, etwa
clippy oder ESLint mit Plugins, startet der Dienst nicht, auch nicht go vet,
staticcheck und gosec. Formatierung und Stil
bleiben bei pre-commit und CI. Einen Syntaxfehler meldet er nur, wenn die Datei vor
der Änderung lesbar war, und nie bei einer Vorlage.

## Trockenlauf

Prüft die Änderung zwischen zwei Commits eines lokalen Repositorys und schreibt
das Ergebnis nach `clawdigger-review/review.md` und `review.json`. Veröffentlicht
wird nichts. Im Ordner des Repositorys:

```sh
mkdir -p ../result
export ANTHROPIC_API_KEY=...
docker run --rm --user "$(id -u):$(id -g)" --env HOME=/tmp --env ANTHROPIC_API_KEY \
  --volume "$PWD:/repository:ro" --volume "$PWD/../result:/result" --workdir /result \
  ghcr.io/the78mole/clawdiggertunnelvision-engine dry-run --repo /repository \
  --base "$(git merge-base main feature)" --head feature --language German
```

- **Es kostet Geld:** Die Aufrufe laufen über deinen API-Schlüssel. Mit
  `--max-cost 2` beginnt kein weiterer Aufruf, sobald 2 $ verbraucht sind. Der
  letzte Aufruf kann das Limit etwas überschreiten.
- **Dein Code geht an Anthropic:** Das Modell bekommt den Diff und jede Datei, die es liest.
- **Prüfer:** Das Image enthält alle. Ohne Docker nutzt `go run ./cmd/clawdigger-engine dry-run` die, die installiert
  sind, und das Ergebnis nennt die, die nicht liefen. opengrep und gitleaks sind noch nicht angebunden.
- **Clean Code:** `--principles DRY KISS` prüft nur diese Prinzipien, `--principles`
  ohne Kürzel keine. Die [Liste der Prinzipien](docs/clean-code_de.md) erklärt alle Kürzel.
- **Zusätzliche Regeln:** `--rules openssf kicad vhdl` schaltet sie ein. Die Liste ersetzt die
  Vorgabe `openssf`. `--rules` ohne Namen schaltet alle aus.
- **Erzeugte Dateien** wie Lock-Dateien und minifizierte Skripte bleiben außen vor.

## Aufbau

| Pfad | Inhalt |
| --- | --- |
| [`cmd`](cmd), [`internal`](internal) | Die Programme in Go: `clawdigger-coordinator` ist der Dienst und hat die Datenbank, `clawdigger-broker` hat die Schlüssel, `clawdigger-web` ist die Webseite, `clawdigger-api` die API mit dem MCP-Server, `clawdigger-webhook` empfängt Webhooks. `clawdigger-engine` macht ein Review und den Trockenlauf, und `clawdigger-checkers` startet die statischen Prüfer. In ihren Containern startet `clawdigger-sandbox` beide. `clawdigger-setup` legt die GitHub App an |
| [`deploy`](deploy) | Docker-Compose-Datei, Beispiel der Einstellungen, Liste der Prüfer im Image |
| [`docs`](docs) | [Installationsanleitung](docs/installation_de.md), [Clean-Code-Prinzipien](docs/clean-code_de.md), [Datenbank](docs/database_de.md) und Logo |
| [`internal/review/rules`](internal/review/rules) | Die Prüfregeln mit ihren Quellen (englisch) |
| [`tools/build_site.py`](tools/build_site.py) | Baut die Übersichtsseite für GitHub Pages |
| [`tools/check_licenses.py`](tools/check_licenses.py) | Prüft die Lizenzen aller Abhängigkeiten |
| [`req`](req) | Anforderungen als StrictDoc-Dokumente |
| [`tests`](tests) | Tests der Container, der Installation und der Werkzeuge. Die der Programme stehen neben ihrem Code |

## Lokal bauen

Du brauchst die Go-Version aus [`go.mod`](go.mod) und git.

```sh
go test ./...
go build -o bin/ ./cmd/...
bin/clawdigger-engine -version
```

Tests zu nicht installierten Prüfern werden übersprungen. Das Image enthält alle, und der Workflow testet sie dort:

```sh
docker build --tag clawdigger:test .
docker run --rm --network none --entrypoint clawdigger-checkers clawdigger:test test
```

Die kleinen Werkzeuge für den Build in [`tools`](tools) sind in Python geschrieben, siehe [CONTRIBUTING_de.md](CONTRIBUTING_de.md#entwicklungsumgebung).

## Versionen und Releases

[HISTORY_de.md](HISTORY_de.md) sagt, was ein Update braucht, wenn eine Version mehr ändert als sonst.

Jeder Push auf `main` ergibt eine neue Version. Der Workflow
[`Build`](.github/workflows/build.yml) berechnet sie mit
[`paulhatch/semantic-version`](https://github.com/PaulHatch/semantic-version)
aus den Commit-Nachrichten seit dem letzten Tag:

| Commit-Nachricht | Wirkung | Beispiel |
| --- | --- | --- |
| enthält `!:` oder `BREAKING CHANGE:` | erste Stelle | aus 1.4.2 wird 2.0.0 |
| enthält `feat:` oder `feat(bereich):` | mittlere Stelle | aus 1.4.2 wird 1.5.0 |
| alles andere | letzte Stelle | aus 1.4.2 wird 1.4.3 |

Der Workflow setzt den Tag `v<version>`, erstellt ein Release und
veröffentlicht GitHub Pages neu:

- **Release:** `ClawDiggerTunnelVision-Requirements-v<version>.html` (Anforderungen in einer Datei).
  Die Notizen bestehen aus dem Abschnitt "Summary" jedes enthaltenen Pull Requests.
- **Signatur:** `ClawDiggerTunnelVision-v<version>.intoto.jsonl` weist nach, aus welchem
  Commit und welchem Workflow die Dateien stammen. Auch jedes Image hat einen solchen Nachweis.
- **Container-Images:** `ghcr.io/the78mole/clawdiggertunnelvision-coordinator`, und dasselbe mit `-broker`, `-engine`, `-web`,
  `-api` und `-webhook`, für amd64 und arm64, mit den Tags `<version>` und `latest`.
- **GitHub Pages:** die [Übersichtsseite](https://the78mole.github.io/ClawDiggerTunnelVision/)
  mit Anforderungen, Testbericht und Coverage.

Eine Datei oder ein Image prüfst du mit der [GitHub CLI](https://cli.github.com/):

```sh
gh attestation verify ClawDiggerTunnelVision-Requirements-v<version>.html --repo the78mole/ClawDiggerTunnelVision
gh attestation verify oci://ghcr.io/the78mole/clawdiggertunnelvision-coordinator:<version> --repo the78mole/ClawDiggerTunnelVision
```

Bei einem Pull Request baut der Workflow alles, veröffentlicht aber nichts.
Die Übersichtsseite hängt als Artefakt `site` am Lauf.

Der Workflow [`OpenSSF Scorecard`](.github/workflows/scorecard.yml) bewertet nach jedem
Push auf `main` und einmal pro Woche, wie gut das Repository abgesichert ist. Das Badge
oben führt zum Ergebnis. [`CodeQL`](.github/workflows/codeql.yml) sucht im Code und in den
Workflows nach Sicherheitslücken, auch bei jedem Pull Request. [`Fuzzing`](.github/workflows/fuzz.yml)
gibt zufällige Eingaben an die Parser für fremden Text.

### Übersichtsseite

Die Startseite auf GitHub Pages zeigt Kennzahlen auf Kacheln: Stand der
Umsetzung der Anforderungen, Verknüpfung mit dem Code, Tests und
Testabdeckung. Jede Kachel führt zu den
Details. Die Kennzahlen gibt es auch in `/metrics.json`.

## Anforderungen

Die Anforderungen stehen als StrictDoc-Dokumente in [`req/sdoc`](req/sdoc).
[`req/README_de.md`](req/README_de.md) beschreibt den Export und das Ändern im
Browser. Der aktuelle Stand von `main` steht unter
<https://the78mole.github.io/ClawDiggerTunnelVision/requirements/>.

## Mitmachen

Fehlerberichte, Wünsche und Pull Requests sind willkommen.
[CONTRIBUTING_de.md](CONTRIBUTING_de.md) beschreibt den Ablauf, die
Entwicklungsumgebung und die Checkliste für Pull Requests. Melde
Sicherheitslücken bitte wie in [SECURITY_de.md](SECURITY_de.md) beschrieben.

## Lizenz

ClawDiggerTunnelVision steht unter der [MIT-Lizenz](LICENSE).
