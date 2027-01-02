# Webseite mit Anmeldung hinter dem Nginx Proxy Manager, Schritt für Schritt

English version: [web-page-nginx-proxy-manager.md](web-page-nginx-proxy-manager.md)

Diese Anleitung stellt die Webseite von ClawDigger mit HTTPS und einer Anmeldung über GitHub hinter
den Nginx Proxy Manager und lässt sie in deinem eigenen Netz. Was die Anmeldung macht und was die
Einstellungen bedeuten, steht unter
[Installation, Anmeldung auf der Webseite](installation_de.md#anmeldung-auf-der-webseite). Die
Reihenfolge hat in einer echten Installation mit Nginx Proxy Manager 2.12.3 geklappt.

Die Beispiele benutzen diese Werte, ersetze sie durch deine:

| Beispiel | Bedeutung |
| --- | --- |
| `clawdigger.example.com` | der Name in deinem Browser |
| `192.168.1.20` | Adresse des Rechners mit ClawDigger, die der Proxy erreicht |
| `203.0.113.7` | deine öffentliche Adresse |

Die Webseite muss eingeschaltet sein, und der Proxy muss sie erreichen. Beides steht in `.env`,
siehe [Installation, Webseite](installation_de.md#webseite): `COMPOSE_PROFILES` enthält `web`, und
`CLAWDIGGER_WEB_ADDRESS=192.168.1.20`.

Die Anmeldung kommt vor dem Proxy Host: So ist die Seite unter ihrem neuen Namen nie ohne
Anmeldung erreichbar.

## 1. Name und Zertifikat

`clawdigger.example.com` sollte auf die Adresse des Proxys in deinem Netz zeigen. Let's Encrypt
erreicht einen solchen Namen nicht von außen, sein Zertifikat braucht darum die *DNS Challenge*
unter *SSL Certificates* im Nginx Proxy Manager. Ein Wildcard-Zertifikat wie `*.example.com` passt
auch, aber nur für Namen mit genau einem Teil davor.

## 2. GitHub App

Öffne deine App unter [GitHub Apps](https://github.com/settings/apps), *Edit*.

1. *General*, *Identifying and authorizing users*, *Redirect URI*:
   `https://clawdigger.example.com/sign-in/github/callback`. Der Haken bei *Allow wildcard matching*
   bleibt aus, ebenso *Request user authorization (OAuth) during installation*. *Save changes*.
2. Notiere die *Client ID* oben auf derselben Seite.
3. *Credentials*, *Client secrets*, *New secret*. GitHub zeigt es nur einmal, lass die Seite also
   offen, bis der nächste Schritt fertig ist.

## 3. Geheimnis und Passwort

Im Ordner mit `compose.yml`:

```sh
sudo install -d -m 500 -o 10001 web-secrets
read -rsp 'Client Secret: ' s && printf %s "$s" |
  sudo install -m 400 -o 10001 /dev/stdin web-secrets/github-client-secret; unset s
```

`read -s` ist für bash. Es zeigt nicht, was du einfügst, und das Geheimnis landet nicht im Verlauf
der Shell.

Für die Tage, an denen GitHub nicht erreichbar ist, erzeuge auch ein Passwort. Der Befehl gibt eine
Zeile aus, die mit `v1:` beginnt:

```sh
docker compose run --rm --no-deps web password
```

Diese Zeile ist nicht das Passwort, aber wer sie hat, kann Passwörter dagegen ausprobieren. Sie
gehört nur in `clawdigger.yml`.

## 4. Anmeldung einschalten

Trage `web.address: https://clawdigger.example.com` und `web.sign_in` in `clawdigger.yml` ein, wie
unter [Installation](installation_de.md#anmeldung-auf-der-webseite) gezeigt. Steht der Hash darin,
sollte sonst niemand die Datei lesen. Die Container laufen als Benutzer 10001 und müssen es:

```sh
sudo chgrp 10001 clawdigger.yml && sudo chmod 640 clawdigger.yml
docker compose up -d --force-recreate service web
```

Beide Container brauchen die Änderung: `web` zeigt das Formular, und `service` entscheidet, wer sich anmelden darf.

**Prüfen:** Die Seite führt zur Anmeldung, egal was du öffnest.

```sh
curl -s -o /dev/null -w '%{http_code} %{redirect_url}\n' \
  -H 'Host: clawdigger.example.com' http://192.168.1.20:8080/    # 303 .../sign-in
```

Hat der Rechner eine Adresse, die nur der Proxy erreicht, ändere `CLAWDIGGER_WEB_ADDRESS` in `.env`
jetzt auf diese und starte `docker compose up -d`. Die Seite antwortet dann
im übrigen Netz nicht mehr unverschlüsselt.

## 5. Access List und Proxy Host

Im Nginx Proxy Manager unter *Access Lists*, *Add Access List*. *Authorization* bleibt leer. Erlaube
unter *Access* die Adressen deines eigenen Netzes, zum Beispiel `192.168.0.0/16`. Der Rest wird von
selbst abgewiesen. Danach *Hosts*, *Proxy Hosts*, *Add Proxy Host*:

1. *Details*: Domain Name `clawdigger.example.com`, Schema `http`, `192.168.1.20`, Port `8080` und
   **die Access List**. *Cache Assets* bleibt aus, denn es würde Dateien an der Liste vorbei
   ausliefern.
2. *Custom locations*: leer.
3. *SSL*: das Zertifikat aus Schritt 1, *Force SSL*.
4. *Advanced*: nur diese Zeile.

   ```nginx
   set_real_ip_from unix:;
   ```

   Der Nginx Proxy Manager glaubt dem Header `X-Real-IP`, wenn eine Anfrage von einer privaten
   Adresse, von Cloudflare oder von CloudFront kommt. Dann könnte sich ein Absender als Gerät aus
   deinem Netz ausgeben. Mit dieser Zeile glaubt er niemandem. Betreibe keinen solchen Dienst
   vor diesem Namen. Die Seite ist nur für dein Netz, und die Liste sähe den Dienst statt des
   Besuchers. Lege hier keine `location` an, für sie würde die
   Access List nicht gelten.

**Prüfen:** aus deinem Netz und, falls der Proxy auch das Internet bedient, über deine öffentliche
Adresse.

```sh
url=clawdigger.example.com
curl -s -o /dev/null -w '%{http_code}\n' "http://$url/"     # 301, Force SSL wirkt
curl -s -o /dev/null -w '%{http_code}\n' "https://$url/"    # 303, weiter zur Anmeldung
curl -s -o /dev/null -w '%{http_code}\n' --resolve "$url:443:203.0.113.7" "https://$url/"    # 403
```

Die letzte Zeile sagt nur etwas aus, wenn im Log des Proxy Hosts dazu deine öffentliche Adresse als
*Client* steht. Sonst teste mit einem Telefon außerhalb deines WLANs. Stehen Besucher aus dem
Internet mit einer privaten Adresse da, lässt die Liste sie hinein: Behebe das zuerst.

## 6. Anmelden

Öffne `https://clawdigger.example.com`, melde dich mit GitHub an, melde dich ab und melde dich noch
einmal mit Name und Passwort an. So weißt du, dass das Passwort geht, bevor du es brauchst.

## Wenn etwas nicht geht

| Was du siehst | Grund |
| --- | --- |
| GitHub meldet eine falsche `redirect_uri` | Die *Redirect URI* in der App und `web.address` stimmen nicht genau überein |
| *GitHub hat die Anmeldung nicht bestätigt* | `docker compose logs web` nennt den Grund, zum Beispiel ein falsches Client Secret |
| *Das GitHub-Konto ... darf sich hier nicht anmelden* | Das Konto steht nicht in `accounts`, oder ein anderes hat diesen Namen hier schon benutzt. Die Seite zeigt seine Nummer, die du stattdessen eintragen kannst. Starte danach `service` und `web` neu wie in Schritt 4 |
| *The coordinator of the service does not answer* | Der Container `service` läuft nicht oder ist gerade erst gestartet: `docker compose logs service` |
| *Diese Anmeldung ist abgelaufen* | Es sind mehr als zehn Minuten vergangen, die Anmeldung wurde zweimal begonnen, oder der Browser nimmt keine Cookies an |
| 403 vom Proxy | Deine Adresse steht nicht in der Access List. Das Log des Proxy Hosts zeigt, welche er sieht |
| *Unknown name* | Der Proxy gibt den Header `Host` nicht weiter, oder in `web.address` steht ein anderer Name |
| 502 | Der Proxy erreicht die Seite nicht, sieh nach `CLAWDIGGER_WEB_ADDRESS` |
| Der Container `web` startet nicht | `docker compose logs web`, oft ein leeres Geheimnis oder ein beschädigter Hash |

Nach jedem Neustart der Webseite, auch nach einem Update, muss sich jeder neu anmelden.
