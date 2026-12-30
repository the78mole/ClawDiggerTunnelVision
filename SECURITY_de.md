# Sicherheit

> 🇬🇧 English version: [SECURITY.md](SECURITY.md)

## Unterstützte Versionen

Sicherheitskorrekturen gibt es für die jeweils neueste Version.

## Eine Sicherheitslücke melden

Bitte melde Sicherheitslücken nicht als öffentliches Issue. Nutze die private
Meldung von GitHub: im Repository unter **Security** den Knopf
[**Report a vulnerability**](https://github.com/the78mole/ClawDiggerTunnelVision/security/advisories/new).

Hilfreich sind die Version von ClawDiggerTunnelVision, das Betriebssystem und eine
Beschreibung, wie sich das Problem auslösen lässt.

ClawDiggerTunnelVision ist ein Freizeitprojekt. Eine Antwort kommt so schnell wie
möglich, eine feste Frist gibt es nicht.

## Was dazugehört

Der Dienst hält einen API-Schlüssel und den privaten Schlüssel einer GitHub App
und liest fremden Code. Er schreibt in Pull Requests und könnte mit einem
optionalen Recht auch Code schreiben. Relevant sind vor allem:

- Wege, auf denen der Inhalt eines Pull Requests Code ausführt, an einen
  Schlüssel gelangt oder das Review lenkt,
- Reviews, die sich ohne Berechtigung auslösen lassen,
- Probleme in der Veröffentlichung (Releases, Projektseite, Workflows).
