# Webhooks hinter dem Nginx Proxy Manager, Schritt für Schritt

English version: [webhooks-nginx-proxy-manager.md](webhooks-nginx-proxy-manager.md)

Diese Seite geht die Einrichtung in der Reihenfolge durch, die in einer echten Installation
geklappt hat, mit einer Prüfung nach jedem Schritt. Wozu Webhooks gut sind und was die
Einstellungen bedeuten, steht unter [Installation, Webhooks](installation_de.md#webhooks).
Ausprobiert mit Nginx Proxy Manager 2.12.3, der in Docker mit `network_mode: host` läuft.

Die Beispiele benutzen diese Werte, ersetze sie durch deine:

| Beispiel | Bedeutung |
| --- | --- |
| `webhook.example.com` | der Name im Internet, den GitHub aufruft |
| `192.168.1.20` | Adresse des Rechners mit ClawDigger, die der Proxy erreicht |
| `8081` | Port des Empfängers |

Die App kommt zuletzt: Erst dann schickt GitHub etwas, und bis dahin ist alles davor geprüft.

## 1. Name und Ports

`webhook.example.com` muss auf deinen Internetanschluss zeigen, und der Router muss die Ports 80
und 443 an den Proxy weiterleiten. Port 80 braucht das Zertifikat von Let's Encrypt.

```sh
dig +short webhook.example.com @1.1.1.1
```

Ein Wildcard-Zertifikat für `*.example.com` gilt für `webhook.example.com`, aber nicht für einen
Namen mit einem Teil mehr wie `webhook.clawdigger.example.com`. Schritt 3 fordert darum ein
eigenes Zertifikat an.

## 2. Empfänger

Erzeuge das Geheimnis, trage die drei Zeilen in `.env` ein und starte den Empfänger wie unter
[Installation, Webhooks, Schritt 1](installation_de.md#webhooks). Nimm für
`CLAWDIGGER_WEBHOOK_ADDRESS` die Adresse, die der Proxy erreicht. Hat der Rechner dafür eine zweite
Netzwerkkarte, gib ihr eine feste Adresse: Docker kann den Port nur öffnen, wenn es die Adresse
beim Start schon gibt.

**Prüfen**, auf dem Rechner des Proxys:

```sh
curl -s -o /dev/null -w '%{http_code}\n' -d '' http://192.168.1.20:8081/webhook    # 401
```

401 ist richtig: Der Empfänger antwortet und lehnt eine Anfrage ohne Signatur ab.

## 3. Proxy Host

Im Nginx Proxy Manager unter *Hosts*, *Proxy Hosts*, *Add Proxy Host*:

1. *Details*: Domain Name `webhook.example.com`, Schema `http`, `192.168.1.20`, Port `8081`.
   *Cache Assets* und *Websockets Support* bleiben aus. *Access List*: *Publicly Accessible*, der
   Filter kommt mit dem vierten Punkt.
2. *Custom locations*: leer.
3. *SSL*: *Request a new SSL Certificate*, *Force SSL*, deine E-Mail-Adresse, den Bedingungen von
   Let's Encrypt zustimmen.
4. *Advanced*: der Inhalt von
   [deploy/nginx-proxy-manager.conf](../deploy/nginx-proxy-manager.conf). Vergleiche vorher seine
   `allow`-Zeilen mit den heutigen Adressen von GitHub:

   ```sh
   curl -s https://api.github.com/meta | jq -r '.hooks[] | "    allow \(.);"'
   ```

5. *Save*, danach den Host noch einmal öffnen und unter *SSL* nachsehen. **Mit 2.12.3 war *Force
   SSL* wieder aus**, nachdem der Host zusammen mit einem neuen Zertifikat angelegt wurde. Schalte
   es ein und speichere.

**Prüfen**, auf einem beliebigen Rechner außer dem Proxy:

```sh
url=webhook.example.com
curl -s -o /dev/null -w '%{http_code}\n' "http://$url/webhook"             # 301, Force SSL wirkt
curl -s -o /dev/null -w '%{http_code}\n' -d '' "https://$url/webhook"      # 403, du bist nicht GitHub
curl -s -o /dev/null -w '%{http_code}\n' "https://$url/"                   # 404, sonst ist nichts offen
```

Sieh danach ins Log des Proxy Hosts, `/data/logs/proxy-host-NUMMER_access.log` im Container des
Proxys. Besucher aus dem Internet müssen dort mit ihrer öffentlichen Adresse als *Client* stehen.
Steht dort eine private, siehe [Installation, Webhooks, Schritt 2](installation_de.md#webhooks),
sonst weist der Filter auch GitHub ab.

Wundere dich nicht über Fremde in diesem Log. Jedes neue Zertifikat steht in öffentlichen Listen,
und die ersten Scanner kommen nach Sekunden. Sie bekommen 404.

## 4. GitHub App

Öffne deine App unter [GitHub Apps](https://github.com/settings/apps), *Edit*.

1. *General*, *Webhook*: Haken bei *Active*. *Webhook URL*: `https://webhook.example.com/webhook`.
2. *Secret*: der Inhalt der Datei. So zeigst du ihn auf dem Rechner mit ClawDigger an:

   ```sh
   sudo cat secrets/webhook-secret
   ```

3. *SSL verification* bleibt an. *Save changes*. GitHub schickt sofort eine erste Zustellung.
4. *Permissions & events*, *Subscribe to events*: *Pull request*, *Issue comment* und *Pull request
   review thread*. *Save changes*. *Issue comment* bietet GitHub nur an, wenn die App das Recht
   *Issues* mit *Read-only* oder *Read and write* hat. Fehlt es, setze es vorher auf derselben
   Seite, speichere und nimm das neue Recht in der Installation der App an. Ohne dieses Ereignis
   gehen Befehle auch, aber erst, wenn der Dienst selbst nachsieht.

**Prüfen:** Unter *Advanced*, *Recent Deliveries* steht `ping` mit der Antwort 200. Damit stimmen
Name, Zertifikat, Filter und Geheimnis. Der Empfänger schreibt dafür nichts in sein Log.

## 5. Ausprobieren

Schreibe `@clawdigger help` in einen Pull Request. Heißt deine App anders, nimm den Namen aus ihrer
Adresse `github.com/apps/NAME`: Der Dienst reagiert nur auf diesen. Das Repository muss in
`repositories` und in `publish` stehen, und du brauchst das Recht für
[Befehle](installation_de.md#befehle-im-pull-request). Das startet kein Review und kostet nichts.
*Recent Deliveries* zeigt dann `issue_comment.created` mit der Antwort 202, und das Log nennt das
Repository:

```sh
docker compose logs webhook    # msg="named by a webhook" repository=owner/name
```

Starte zum Schluss den Rechner mit ClawDigger einmal neu und prüfe, ob
`docker compose ps` den Empfänger wieder zeigt.

## Wenn etwas nicht geht

| Was du siehst | Grund |
| --- | --- |
| *Recent Deliveries* zeigt keine Antwort | Name, Ports 80 und 443 oder das Zertifikat |
| 200 `nothing to do` bei einem Befehl | Der Kommentar ist nicht in einem Pull Request, oder ein Bot hat ihn geschrieben |
| 401 | Das Geheimnis in der App ist nicht das aus der Datei |
| 403 | Der Proxy hält den Absender nicht für GitHub: Die Adressen von GitHub haben sich geändert, oder der Proxy sieht eine private Adresse |
| 404 | Die URL in der App endet nicht mit `/webhook` |
| 502 oder 504 | Der Proxy erreicht den Empfänger nicht, wiederhole die Prüfung aus Schritt 2 |
| 202, aber keine Reaktion | Das Repository steht nicht unter `repositories` oder nicht unter `publish`, der Befehl nennt eine andere App, oder sein Autor darf keine Befehle geben. Sonst `docker compose logs service`: Beschwert er sich über das Volume `wake`, vergleiche deine `compose.yml` mit der aktuellen |

Bis es repariert ist, sieht ClawDigger weiterhin selbst nach, siehe
[Installation, Webhooks](installation_de.md#webhooks).

**Geheimnis wechseln:** Erzeuge es noch einmal wie in Schritt 2, dann `docker compose restart
webhook`, und trage es in der App ein. **Webhooks abschalten:** Nimm in der App den Haken bei
*Active* weg, dann `webhook` aus `COMPOSE_PROFILES`, führe `docker compose rm -sf webhook` aus und
lösche den Proxy Host.
