# Wie die Installation funktioniert und wozu sie welches Recht braucht

English version: [how-it-works.md](how-it-works.md)

ClawDigger prüft Pull Requests auf GitHub. Es läuft auf deinem eigenen Rechner und nutzt zwei Helfer: Claude, ein
Sprachmodell von Anthropic, und statische Analysewerkzeuge. Das sind Programme, die Code nach Fehlern absuchen, ohne ihn
auszuführen.

Alle Befehle und Einstellungen stehen in der [Installationsanleitung](installation_de.md).

## Was brauche ich?

- Einen Rechner mit Docker und Docker Compose, der immer an ist, und darauf einen Browser für die Einrichtung.
- Ein GitHub-Konto, das Apps anlegen und in deinen Repositorys installieren darf.
- Einen [API-Schlüssel für Claude](https://platform.claude.com/settings/keys). Die Nutzung rechnet Anthropic mit dir ab.

## Was passiert bei der Installation?

Du startest ein Skript im Ordner des Projekts:

```sh
deploy/install.sh
```

1. **Es baut das Programm.** Docker packt alles, was es braucht, in Pakete, die Images heißen. Das größte hat etwa
   1,3 GB.
2. **Es stellt ein paar Fragen:**
   - Welche Repositorys sollen geprüft werden? Schreibe sie als `OWNER/NAME`.
   - Sollen Reviews in die Pull Requests geschrieben werden oder nur auf der Webseite stehen?
   - Welches Passwort soll die Webseite haben? Der Benutzername ist `admin`.
   - Wie lautet dein API-Schlüssel für Claude? Beim Tippen siehst du ihn nicht.
   - Soll es auch für andere Konten arbeiten, etwa deine Organisationen? Wenn nicht, drücke nur Enter.
   - Soll es die GitHub App jetzt anlegen, oder hast du schon eine? Bei einer neuen: Darf ClawDigger auch seine eigenen
     Unterhaltungen schließen, sobald ein Befund behoben ist? Im Zweifel sag Nein.
3. **Es legt mit dir die GitHub App an.** Der nächste Abschnitt zeigt die Klicks.
4. **Es startet ClawDigger und prüft alles.** Die Prüfung kostet nichts. Danach ist die Webseite unter
   <http://127.0.0.1:8080> erreichbar, und zwar nur von diesem Rechner aus.

Pull Requests, die schon offen sind, werden ausgelassen. So verursacht der erste Start keine große Rechnung. Wo Reviews in
Pull Requests geschrieben werden, startet der Kommentar `@clawdigger review` trotzdem eines. Statt
`clawdigger` schreibst du den Namen deiner App.

## Was muss ich anklicken?

1. Öffne <http://127.0.0.1:8090>. Diese kleine Seite kommt vom Skript. Nur dein Rechner erreicht sie, und sie
   endet, sobald es die App gibt, oder nach einer Stunde.
2. Klicke auf **Continue to GitHub**. GitHub zeigt ein Formular, in dem die Rechte schon eingetragen sind.
3. Bestätige den Namen oder wähle einen anderen, und lege die App an. GitHub übergibt ihren privaten Schlüssel direkt
   dem Skript. Du musst also nichts herunterladen oder kopieren.
4. GitHub fragt, wo die App installiert werden soll. Wähle **Only select repositories** und dann deine Repositorys.

Auf diesen Schritt wartet das Skript etwa zehn Minuten. Brauchst du länger, rufe danach `deploy/install.sh check` auf.

Hast du schon eine App, gibst du stattdessen ihre App ID und den Pfad ihrer Schlüsseldatei ein.

**Mehrere Konten:** Dann ist die neue App öffentlich, denn sonst lässt GitHub andere Konten sie nicht installieren. Installiere
sie in jedem davon. Auch Fremde können sie installieren, aber ClawDigger [tut für sie nichts](installation_de.md#mehrere-konten).

## Warum eine GitHub App?

Eine GitHub App ist ein Konto für ein Programm. Die Alternative wäre ein persönliches Zugriffstoken, eine Art Passwort,
das in deinem Namen handelt. Die App ist hier besser:

- Ihre Kommentare erscheinen unter ihrem eigenen Namen, nicht unter deinem.
- Sie arbeitet mit Ausweisen, die nach einer Stunde ablaufen.
- Nur Apps dürfen Einträge bei den Checks eines Commits schreiben.

**Angelegt heißt nicht installiert.** Eine neue App gibt es zwar, sie kann aber keines deiner privaten Repositorys öffnen und
nirgends schreiben. Erst wenn du sie in einem Repository *installierst*, bekommt sie dort ihre Rechte. Wähle deshalb
einzelne Repositorys aus: Mit *All repositories* käme die App auch an solche, die ClawDigger nicht braucht, und an jedes
neue.

## Wozu braucht sie welches Recht?

| Recht | Wofür | Ohne das Recht |
| --- | --- | --- |
| Metadata: lesen | Name und Grunddaten des Repositorys. GitHub verlangt es immer | Nicht möglich |
| Contents: lesen | Den Code lesen | Keine Reviews |
| Contents: **schreiben**, nur wenn du Ja gesagt hast | Eigene Unterhaltungen schließen | Du schließt sie selbst |
| Pull requests: lesen und schreiben | Die Änderung lesen. Leitfaden, Review und Kommentare schreiben, und freigeben, falls du das einschaltest | Ohne Schreiben stehen Ergebnisse nur auf der Webseite |
| Issues: lesen und schreiben | 👀 an einem Befehl zeigen, falls GitHub es sonst ablehnt, und das Review eines ganzen Repositorys als Issue schreiben | Das 👀 fehlt vielleicht, und das Ergebnis bleibt auf der Webseite |
| Checks: lesen und schreiben | Den Zustand des Reviews am Commit zeigen, und vor einer Freigabe die Ergebnisse deiner Tests lesen | Kein solcher Eintrag und keine Freigaben |
| Commit statuses: lesen | Dieselben Ergebnisse von Testsystemen, die den älteren Weg nutzen | Keine Freigaben in privaten Repositorys |

Die neue App bekommt diese ganze Liste, auch wenn du Reviews nur auf der Webseite sehen willst. Rechte kannst du in den
Einstellungen der App wieder wegnehmen.

**Warum braucht das Schließen einer Unterhaltung Schreibrechte für Code?** GitHub hat dafür kein kleineres Recht. ClawDigger
nutzt es noch für eine weitere Sache: Wenn du auf der Webseite ein anderes Repository aktivierst und es dort schreiben darf,
schlägt es eine fehlende Einstellungsdatei, `.clawdigger.yml`, als Pull Request vor. Wenn du das Recht gibst, schütze deinen
Hauptbranch mit einer Regel, die auch für Apps gilt.

**Freigaben sind zunächst aus.** Wenn du sie [einschaltest](installation_de.md#pull-requests-freigeben), entscheiden feste
Regeln, nicht das Modell.

## Was läuft auf meinem Rechner?

ClawDigger besteht aus mehreren Containern. Ein Container ist ein Programm in einer geschlossenen Kiste, das nur sieht, was
du ihm gibst.

```mermaid
flowchart LR
    you["Du, im Browser"] --> web["web: die Webseite"]
    web <-->|"Ergebnisse und Aufträge"| service["service: plant und schreibt Reviews"]
    service <-->|"Dateien, Befunde, Fragen an Claude"| engines["engine-1 bis engine-4: machen die Reviews, kein Netzwerk"]
    service <-->|"Dateien, Meldungen"| checkers["checkers: startet die Analysewerkzeuge, kein Netzwerk"]
    service <-->|"bittet um einen Ausweis und fragt Claude"| broker["broker: hat die Schlüssel"]
    service <-->|"liest und schreibt mit dem Ausweis"| github["GitHub"]
    broker -->|"holt den Ausweis"| github
    broker <-->|"Fragen und Antworten"| claude["Claude bei Anthropic"]
```

- **`service`** entscheidet alles und hat als einziger Zugriff auf die Datenbank. Auch die Webseite fragt ihn.
- **`engine-1` bis `engine-4`** machen jeweils ein Review auf einmal. Sie lesen den Code. Jede
  Datei und jede Antwort von Claude bekommen sie von `service`. Normalerweise arbeiten zwei gleichzeitig, und du kannst
  [das ändern](installation_de.md#mehrere-reviews-gleichzeitig).
- **`checkers`** startet die Analysewerkzeuge für alle Reviews, eines nach dem anderen.
- **`broker`** hat die Schlüssel, siehe den nächsten Abschnitt.
- Zwei weitere Container laufen nur, wenn du willst: `api` für [Programme und Sprachmodelle](installation_de.md#api-und-mcp-server)
  und `webhook` für [Nachrichten von GitHub](installation_de.md#webhooks).

Einmal pro Minute fragt `service` GitHub nach Neuem. Deshalb musst du keinen Port zum Internet öffnen.

## Wo sind meine Schlüssel?

Beide Schlüssel liegen im Ordner `deploy/secrets`, den git ignoriert. Nur der Benutzer der Container und der
Administrator deines Rechners können die Dateien lesen. Vom Passwort für die Webseite steht in `deploy/clawdigger.yml`
nur ein Hash, ein Wert, aus dem es sich nicht einfach zurücklesen lässt.

Während ClawDigger läuft, hat nur der Container `broker` die beiden Schlüssel. `service` bittet ihn um einen Ausweis, ein
sogenanntes Token. Es gilt etwa eine Stunde, für ein Repository und einen Zweck, zum Beispiel „lesen“ oder „einen
Kommentar schreiben“.

## Was passiert mit meinem Code?

- **Ein Teil geht an Anthropic:** die Änderung, die Beschreibung des Pull Requests und die Dateien, die das Modell liest, um
  sie zu verstehen.
- **Er wird nie ausgeführt.** ClawDigger und die Analysewerkzeuge lesen ihn nur. Das passiert in einem Container ohne
  Netzwerk und ohne Schlüssel, der nach jedem Review geleert wird.
- **Die Ergebnisse bleiben bei dir,** in einer Datenbank auf deinem Rechner, und auf GitHub, falls du das erlaubt hast. Dann
  können alle, die das Repository lesen können, auch die Reviews lesen.

Das alles macht Schäden unwahrscheinlicher und kleiner. Vollständige Sicherheit kann keine Software versprechen.

## Wer kann etwas starten?

Von sich aus prüft ClawDigger nur Pull Requests von Maintainern. Das sind Personen mit der Rolle *Maintain* oder *Admin*. Nur
sie können [Befehle](installation_de.md#befehle-im-pull-request) geben, etwa `@clawdigger review`. Befehle von anderen
werden ignoriert. Beides kannst du in `deploy/clawdigger.yml` ändern. Auch wer sich auf der Webseite anmeldet, kann
Reviews starten.

## Was kostet das?

ClawDigger ist kostenlos. Du bezahlst Anthropic für das, was Claude liest und schreibt. Als erste Schätzung rechnet
ClawDigger beim voreingestellten Modell mit etwa 0,70 Dollar für ein Review und 0,04 Dollar mehr je 100 geänderte Zeilen.
Später nutzt es deine eigenen Zahlen.

| Limit | Voreinstellung |
| --- | --- |
| 5 Stunden | 6 Dollar |
| Woche | 23 Dollar |
| Monat | 100 Dollar |

Ist ein Limit erreicht, warten neue Reviews. Ein begonnenes wird noch fertig, ein Limit kann also etwas überschritten werden.
Der Befehl `@clawdigger review force` übergeht die Limits. Du kannst sie ändern und [hart](installation_de.md#limits) machen:
Dann geht nichts mehr darüber hinaus. Setze in jedem Fall auch in der Claude Console ein Limit für den Schlüssel.

## Was kann ich später tun?

```sh
deploy/install.sh          # nach einer Änderung noch einmal, baut und startet neu
deploy/install.sh check    # prüft Schlüssel und Rechte, kostet nichts
deploy/install.sh keys     # einen anderen API-Schlüssel für Claude eingeben
deploy/install.sh limits   # die Limits für die Kosten ändern
deploy/install.sh accounts # auch für andere Konten arbeiten, etwa eine Organisation
deploy/install.sh app      # die GitHub App neu anlegen oder eine andere nutzen
```

Wenn du Rechte auf GitHub änderst, musst du sie auch für die Installation der App annehmen. Hast du schon ein älteres
ClawDigger, lies zuerst, [was ein Update übernimmt](installation_de.md#update-von-einer-früheren-version).

Jedes Repository kann eigene Einstellungen haben, in der `.clawdigger.yml` oder im Ordner `.clawdigger`. Dort kann es auch
[eigene Prüfregeln](installation_de.md#eigene-regeln) ablegen. Beides zählt erst, wenn es im Ziel-Branch steht. Ein Pull
Request kann also die Regeln für sich selbst nicht ändern.

## Wie werde ich es wieder los?

1. Stoppe ClawDigger und lösche seine Daten und Images. **Das löscht auch alle gespeicherten Reviews:**

   ```sh
   cd deploy
   docker compose --profile '*' down --volumes --rmi all
   ```

2. Lösche im selben Ordner die Schlüssel und Einstellungen. `sudo` ist nötig, weil die Schlüssel dem Benutzer der Container
   gehören:

   ```sh
   sudo rm -rf secrets web-secrets clawdigger.yml .env
   ```

3. Deinstalliere die App unter [Installed GitHub Apps](https://github.com/settings/installations): *Configure*, *Uninstall*.
4. Lösche die App unter [GitHub Apps](https://github.com/settings/apps): *Edit*, *Advanced*, *Delete GitHub App*. Bei
   einer Organisation findest du beide Seiten in den Einstellungen der Organisation.
5. Lösche den API-Schlüssel in der [Claude Console](https://platform.claude.com/settings/keys).

Danach kannst du den Ordner des Projekts löschen. Kommentare und Reviews auf GitHub bleiben dort stehen, und Docker
behält vielleicht Dateien vom Bauen in seinem Cache.
