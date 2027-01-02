# Geschichte

> 🇬🇧 English version: [HISTORY.md](HISTORY.md)

Was sich aus Gründen der Sicherheit geändert hat, und was ein Update braucht. Alles andere steht in den
[Releases](https://github.com/the78mole/ClawDiggerTunnelVision/releases).

## ClawDigger in Go, Januar 2027

ClawDigger ist jetzt in Go geschrieben und besteht aus kleinen Programmen, jedes in einem eigenen Container und nur mit dem, was es
braucht.

| Teil | Was jetzt gilt |
| --- | --- |
| Schlüssel | Nur `broker` hat sie. Er gibt Token heraus, die eine Stunde, für ein Repository und für einen Zweck gelten, und nur für aktive Repositorys |
| Dateien von Fremden | Sie werden nur in Containern ohne Netz, Schlüssel und Daten gelesen: ein Review in `engine-1` bis `engine-4`, die statischen Prüfer in `checkers`. Nach jeder Aufgabe werden alle Programme beendet und alle Ordner geleert |
| Anfragen an das Modell | Der Koordinator prüft und bezahlt jede Anfrage eines Reviews. Limits werden vor jeder Anfrage geprüft |
| Entscheidungen | Nur der Koordinator hat die Datenbank und entscheidet über Rechte und Aufträge. Webseite, API und Broker fragen ihn, jeder über einen eigenen Socket |
| Token für Programme | Sie gehören zur Nummer eines Repositorys und nicht zu seinem Namen, und enden, wenn sich ihr Ersteller nicht mehr anmelden darf |
| GitHub App | Sie arbeitet nur für die Konten in den Einstellungen und die Besitzer der Repositorys dort, auch wenn sie öffentlich ist und andere sie installieren |
| Webseite | Sie startet nur mit einer Anmeldung, oder wenn die Einstellungen sagen, dass sie für alle offen ist |
| Grenzen | Die Prüfungen eines Reviews haben Grenzen für Zeit, Speicher und Ausgabe |

**Update:** [Update von einer früheren Version](docs/installation_de.md#update-von-einer-früheren-version) sagt, was zu tun ist.

- **Nötig:** die neue `compose.yml`, eine Anmeldung für die Webseite und neue Token für Programme. Ist die App in mehreren Konten
  installiert, auch [`github.accounts`](docs/installation_de.md#mehrere-konten).
- **Übernommen werden** Reviews, Kosten, Limits und was du auf der Webseite gewählt hast. Nur ab Version 0.43.0.
- **Der Weg zurück** ist jederzeit möglich, weil die frühere Datenbank nie geändert wird.

**Weggefallen:** das Python-Paket im Release, der Befehl `clawdigger` und das Image ohne Endung. Was sie ersetzt:

| Vorher | Jetzt |
| --- | --- |
| `clawdigger status`, `show`, `review`, `publish` | `docker compose exec service /program status` und so weiter |
| `clawdigger dry-run` | `clawdigger-engine dry-run`, siehe [README](README_de.md#trockenlauf) |
| `clawdigger analysers` | `clawdigger-checkers test` |
| `ghcr.io/the78mole/clawdiggertunnelvision` | dasselbe mit `-coordinator`, `-broker`, `-engine`, `-web`, `-api` oder `-webhook` |

Die Adressen der API und die Werkzeuge des MCP-Servers bleiben, wie sie sind.
