"""Web page that shows reviews, queue, repositories, consumption and limits.

It runs in a process of its own that has no keys and no write access to the
database, only the secret with which people sign in through GitHub. It can only
activate or pause a repository, order a review of all of it and start a waiting review,
which the service then carries out, and create access keys for the API. Titles and findings contain text of strangers, so
everything goes through ``_e`` and the page allows no scripts but the file web.js.

@relation(REV-040, REV-048, REV-049, REV-050, REV-052, REV-057, REV-059, REV-072, REV-074, REV-085, REV-086, REV-087, REV-091, REV-092, REV-093, REV-095, PROP-014, PROP-017, scope=file)
"""

from __future__ import annotations

import contextlib
import ipaddress
import json
import logging
import math
import re
import time
from collections.abc import Callable, Collection, Iterable, Mapping, Sequence
from dataclasses import dataclass
from datetime import date, datetime, timedelta
from html import escape
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from importlib.metadata import version
from importlib.resources import files
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, parse_qsl, quote, urlsplit

from clawdigger import limits, project, signin, starter
from clawdigger.access import DAYS as KEY_DAYS
from clawdigger.access import MAX_DAYS, MAX_NAME, SECURITY, Creator, Key, Keys, is_valid
from clawdigger.control import PUBLISH, QUIET, Control, Repositories
from clawdigger.github import Send, send
from clawdigger.provider import BATCH_SHARE
from clawdigger.publish import confidential
from clawdigger.settings import REPO_FILE, Settings
from clawdigger.signin import SignIn, SignInError
from clawdigger.store import (
    WEB_PAGE,
    Job,
    Store,
    StoreError,
    can_start_now,
    plain,
)

log = logging.getLogger("clawdigger")

PORT = 8080
PAGE = 30  # jobs on one page
DAYS = 30  # days in the chart
#: Seconds between two looks for changes while a browser shows a page.
LOOK = 1.0
#: After so many seconds, the browser is told to look in any case: some things only change with the time, such as
#: limits. Reverse proxies also end connections that stay silent for a minute.
AT_LEAST = 30.0

_HEADERS = {
    "Content-Security-Policy": "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'self'; "
                               "frame-ancestors 'none'",
    "X-Content-Type-Options": "nosniff",
    # With "no-referrer", browsers would hide from do_POST that a form is from this page.
    "Referrer-Policy": "same-origin",
    "Cache-Control": "no-store",
}
#: Logo of GitHub, from its Octicons (MIT license, Copyright GitHub Inc.).
_GITHUB_LOGO = (
    '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="'
    "M10.226 17.284c-2.965-.36-5.054-2.493-5.054-5.256 0-1.123.404-2.336 1.078-3.144-.292-.741-.247-2.314"
    ".09-2.965.898-.112 2.111.36 2.83 1.01.853-.269 1.752-.404 2.853-.404 1.1 0 1.999.135 2.807.382.696-."
    "629 1.932-1.1 2.83-.988.315.606.36 2.179.067 2.942.72.854 1.101 2 1.101 3.167 0 2.763-2.089 4.852-5."
    "098 5.234.763.494 1.28 1.572 1.28 2.807v2.336c0 .674.561 1.056 1.235.786 4.066-1.55 7.255-5.615 7.25"
    "5-10.646C23.5 6.188 18.334 1 11.978 1 5.62 1 .5 6.188.5 12.545c0 4.986 3.167 9.12 7.435 10.669.606.2"
    "25 1.19-.18 1.19-.786V20.63a2.9 2.9 0 0 1-1.078.224c-1.483 0-2.359-.808-2.987-2.313-.247-.607-.517-."
    "966-1.034-1.033-.27-.023-.359-.135-.359-.27 0-.27.45-.471.898-.471.652 0 1.213.404 1.797 1.235.45.65"
    "1.921.943 1.483.943.561 0 .92-.202 1.437-.719.382-.381.674-.718.944-.943"
    '"/></svg>')
_TABS = {"/": "Overview", "/repositories": "Repositories", "/consumption": "Consumption"}
_KEYS = "/keys"
_GERMAN = {
    "Overview": "Übersicht", "Consumption": "Verbrauch", "Limits": "Limits", "Queue": "Warteschlange",
    "Reviews": "Reviews", "Nothing is waiting.": "Nichts wartet.", "No reviews yet.": "Noch keine Reviews.",
    "5 hours": "5 Stunden", "week": "Woche", "month": "Monat", "{} of {}": "{} von {}", "resets {}": "neu ab {}",
    "(in {})": "(in {})", "{} day": "{} Tag", "{} days": "{} Tagen",
    "not begun": "noch nicht begonnen", "Pull request": "Pull Request", "State": "Zustand", "Result": "Ergebnis",
    "Lines": "Zeilen", "Cost": "Kosten", "Date": "Datum", "Next step": "Nächster Schritt", "from {}": "ab {}",
    "Older": "Ältere", "The service was last active at {}.": "Der Dienst war zuletzt um {} aktiv.",
    "The service does not answer. It was last active at {}.":
        "Der Dienst meldet sich nicht. Er war zuletzt um {} aktiv.",
    "The service has not asked GitHub yet.": "Der Dienst hat GitHub noch nicht gefragt.",
    "waiting": "wartet", "running": "läuft", "batch": "in der Batch API", "done": "fertig", "skipped": "übersprungen",
    "refused": "abgelehnt", "superseded": "ersetzt", "failed": "fehlgeschlagen", "before": "vor dem Start offen",
    "No blocking finding": "Kein blockierender Befund", "Blocking findings are open": "Blockierende Befunde sind offen",
    "{} findings": "{} Befunde", "{} finding": "{} Befund", "Findings": "Befunde", "Clean code": "Clean Code",
    "None.": "Keine.", "Static analysers": "Statische Prüfer", "Analyser": "Prüfer", "Files": "Dateien",
    "Messages": "Meldungen", "ran": "gelaufen", "not installed": "nicht installiert",
    "Requirements": "Anforderungen", "Left out": "Weggelassen", "Fixed since the last review": "Seit der letzten Prüfung behoben",
    "Stands since job {}.": "Offen seit Auftrag {}.", "Reason": "Grund", "Finding": "Befund",
    "critical": "kritisch", "high": "hoch", "medium": "mittel", "low": "niedrig",
    "First reported by {}.": "Zuerst gemeldet von {}.", "Model": "Modell", "Commit": "Commit",
    "Input tokens": "Tokens Eingabe", "of them from the cache": "davon aus dem Cache",
    "Output tokens": "Tokens Ausgabe", "Cost per day, last {} days": "Kosten je Tag, letzte {} Tage",
    "Repositories": "Repositories", "active": "aktiv", "paused since {}": "pausiert seit {}", "Paused:": "Pausiert:",
    "Pull requests": "Pull Requests", "Cost, last {} days": "Kosten, letzte {} Tage", "Cost in total": "Kosten gesamt",
    "Details": "Details", "Pause": "Pausieren", "End the pause": "Pause beenden",
    "Nothing new is reviewed here. New pull requests and commands get a comment that says so. When the pause ends, "
    "the reviews that were left out in open pull requests start by themselves.":
        "Hier wird nichts Neues geprüft. Neue Pull Requests und Befehle bekommen einen Kommentar, der das sagt. "
        "Endet die Pause, starten die ausgelassenen Reviews offener Pull Requests von selbst.",
    "Pausing is not possible, because the web page cannot write to the volume control. See the installation guide.":
        "Pausieren ist nicht möglich, weil die Webseite nicht in das Volume control schreiben kann. Siehe Installationsanleitung.",
    "not activated": "nicht aktiviert", "Activate": "Aktivieren", "Activate, but write nothing on GitHub":
        "Aktivieren, aber nichts auf GitHub schreiben", "Deactivate": "Deaktivieren",
    "Update the list": "Liste aktualisieren", "The service asks GitHub for the list.": "Der Dienst holt die Liste von GitHub.",
    "Last update of the list: {}.": "Liste zuletzt aktualisiert: {}.",
    "The list could not be updated: {}": "Die Liste ließ sich nicht aktualisieren: {}",
    "The GitHub App is not installed here.": "Die GitHub App ist hier nicht installiert.",
    "Repositories in which you install the GitHub App appear here by themselves. They cost nothing and get no comments "
    "until you activate them. Then new pull requests are reviewed there.":
        "Repositories, in denen du die GitHub App installierst, erscheinen hier von selbst. Sie kosten nichts und bekommen "
        "keine Kommentare, bis du sie aktivierst. Ab dann werden dort neue Pull Requests geprüft.",
    "The service does nothing here. Once you activate the repository, it reviews new pull requests within your limits, "
    "obeys commands and writes both into the pull requests. If {} is missing, it opens a pull request for it. "
    "Pull requests that are open already are only reviewed after a command.":
        "Der Dienst tut hier nichts. Sobald du das Repository aktivierst, prüft er neue Pull Requests im Rahmen deiner "
        "Limits, befolgt Befehle und schreibt beides in die Pull Requests. Fehlt die Datei {}, öffnet er dafür einen Pull "
        "Request. Schon offene Pull Requests prüft er nur auf Befehl.",
    "Results only stand on this page, nothing is written on GitHub.":
        "Ergebnisse stehen nur auf dieser Seite, auf GitHub wird nichts geschrieben.",
    "Settings of the repository": "Einstellungen des Repositorys", "{} exists.": "{} ist vorhanden.",
    "There is no {}, so the defaults hold.": "Es gibt keine {}, darum gelten die Vorgaben.",
    "The service has opened a pull request that adds {}:": "Der Dienst hat einen Pull Request geöffnet, der {} anlegt:",
    "Create the file on GitHub": "Datei auf GitHub anlegen", "Content to copy": "Inhalt zum Kopieren",
    "The service could not open a pull request for it: {}": "Der Dienst konnte keinen Pull Request dafür öffnen: {}",
    "The service looks for {} in a moment.": "Der Dienst sucht gleich nach {}.",
    "Commands": "Befehle", "Command": "Befehl", "Started by": "Ausgelöst von", "Times": "Anzahl", "Models": "Modelle",
    "automatic review": "automatisches Review", "ClawDigger": "ClawDigger", "not recorded": "nicht festgehalten",
    "Nothing has run yet.": "Noch ist nichts gelaufen.", "none": "keins",
    "Whole repository": "Ganzes Repository", "{}, whole repository": "{}, ganzes Repository", "web page": "Webseite",
    "whole repository": "ganzes Repository", "whole repository, deep": "ganzes Repository, deep",
    "Standard": "Standard", "Deep": "Deep", "Start": "Starten", "Do not start": "Nicht starten", "Stop": "Beenden",
    "Start now": "Jetzt starten",
    "offered": "nicht bestätigt", "Parts": "Teile", "Not reviewed, too large": "Nicht geprüft, zu groß",
    "Reviews all files as they are now. First you see what it will probably cost, and it only starts when you confirm "
    "that.":
        "Prüft alle Dateien so, wie sie jetzt sind. Zuerst siehst du, was es voraussichtlich kostet, und es startet erst, "
        "wenn du das bestätigst.",
    "The result only stands here, because the service writes nothing on GitHub for this repository.":
        "Das Ergebnis steht nur hier, weil der Dienst für dieses Repository nichts auf GitHub schreibt.",
    "The result also becomes an issue on GitHub. What could be a security hole is not in it, but in a private draft of a "
    "security advisory, or only here if GitHub does not allow one.":
        "Das Ergebnis kommt auch als Issue auf GitHub. Was eine Sicherheitslücke sein könnte, steht nicht darin, sondern "
        "in einem privaten Entwurf einer Security Advisory, oder nur hier, wenn GitHub keinen zulässt.",
    "or {} with the Batch API": "oder {} über die Batch API",
    "Use the Batch API: half the price, but it takes many hours":
        "Batch API nutzen: halber Preis, dauert aber viele Stunden",
    "Finished by about (optional)": "Fertig bis etwa (freiwillig)",
    "If batches would take too long for this time, the rest goes on without them. That costs more, at most about as "
    "much as without the Batch API. The limits still hold.":
        "Dauern Batches für diese Uhrzeit zu lange, läuft der Rest rechtzeitig ohne sie weiter. Das kostet mehr, höchstens "
        "etwa so viel wie ohne Batch API. Die Limits gelten weiter.",
    "finished by about {}": "fertig bis etwa {}",
    "Start scheduled": "Geplant starten", "Start at this time": "Zu dieser Zeit starten",
    "The review starts when this time comes next, and reviews the commit named above.":
        "Das Review startet, wenn es das nächste Mal so spät ist, und prüft den oben genannten Commit.",
    "Starts at {}": "Startet um {}", "with the Batch API": "über die Batch API",
    "Issue {}": "Issue {}", "Draft of a security advisory": "Entwurf einer Security Advisory", "On GitHub": "Auf GitHub",
    "is being written": "wird geschrieben", "could not be written": "ließ sich nicht schreiben",
    "Confidential findings only stand here: {}": "Vertrauliche Befunde stehen nur hier: {}",
    "confidential": "vertraulich",
    "The service counts the files. The estimate appears here in a moment.":
        "Der Dienst zählt die Dateien. Gleich erscheint hier die Schätzung.",
    "The service has not taken the order yet.": "Der Dienst hat den Auftrag noch nicht übernommen.",
    "About {}": "Rund {}", "{} lines in {} parts, commit {}, {}": "{} Zeilen in {} Teilen, Commit {}, {}",
    "It uses the same limits as the reviews of pull requests. If they are used up, it waits between two parts and goes "
    "on by itself. Reviews of pull requests come first, but then also have to wait for the limits.":
        "Es zählt zu denselben Limits wie die Reviews von Pull Requests. Sind sie verbraucht, wartet es zwischen zwei "
        "Teilen und läuft von selbst weiter. Reviews von Pull Requests kommen zuerst dran, müssen dann aber auch auf die "
        "Limits warten.",
    "{} of {} parts are finished, {} of about {}.": "{} von {} Teilen sind fertig, {} von rund {}.",
    "Stop at once": "Sofort stoppen", "What is the difference?": "Was ist der Unterschied?",
    "No new part begins. Parts that have begun are still finished, which goes on to cost money and can take hours with "
    "the Batch API.":
        "Es beginnt kein neuer Teil. Begonnene Teile laufen noch fertig. Das kostet weiter Geld und kann mit der Batch API "
        "Stunden dauern.",
    "Parts that have begun are given up, too. What they have cost is lost. Waiting batches are taken back and only cost "
    "something if the model is already working on them.":
        "Auch begonnene Teile werden aufgegeben. Was sie gekostet haben, ist verloren. Wartende Batches werden "
        "zurückgenommen und kosten nur etwas, wenn das Modell schon daran arbeitet.",
    "Finished parts become the result either way.": "Fertige Teile werden in beiden Fällen zum Ergebnis.",
    "Last time:": "Zuletzt:",
    "Repository": "Repository", "Total": "Summe", "Day": "Tag", "This page does not exist.": "Diese Seite gibt es nicht.",
    "Sign in": "Anmelden", "Sign out": "Abmelden", "Sign in with GitHub": "Mit GitHub anmelden", "Name": "Name",
    "Password": "Passwort", "or": "oder", "Sponsor": "Sponsern", "{} stars": "{} Sterne", "ClawDigger on GitHub": "ClawDigger auf GitHub",
    "Access keys": "Zugangsschlüssel", "New access key": "Neuer Zugangsschlüssel", "Create": "Anlegen", "Revoke": "Sperren",
    "May": "Darf", "read": "lesen", "security": "vertrauliche Befunde", "Created": "Angelegt", "Ends": "Endet",
    "{} by {}": "{} von {}", "all": "alle", "no longer valid": "gilt nicht mehr", "All repositories, also later ones":
        "Alle Repositories, auch spätere", "May also read confidential findings":
        "Darf auch vertrauliche Befunde lesen", "Valid for how many days": "Gültig für wie viele Tage",
    "Programs and language models use them to read reviews, repositories and consumption over the API and the MCP server. "
    "A key can change nothing.":
        "Programme und Sprachmodelle lesen damit Reviews, Repositories und Verbrauch über die API und den MCP-Server. Ändern "
        "kann ein Schlüssel nichts.",
    "Without this, a key only learns that there are findings that could be security holes. A language model that reads them "
    "sends them to its provider.":
        "Ohne das erfährt ein Schlüssel nur, dass es Befunde gibt, die Sicherheitslücken sein könnten. Liest ein Sprachmodell "
        "sie, gehen sie an dessen Anbieter.",
    "There are only access keys if the web page has a sign-in. See the installation guide.":
        "Zugangsschlüssel gibt es nur, wenn die Webseite eine Anmeldung hat. Siehe Installationsanleitung.",
    "Give a name, a number of days up to {} and at least one repository.":
        "Gib einen Namen, eine Zahl von Tagen bis {} und mindestens ein Repository an.",
    "Copy the key now. Nobody can see it again later.": "Kopiere den Schlüssel jetzt. Später kann ihn niemand mehr sehen.",
    "Back to the access keys": "Zurück zu den Zugangsschlüsseln",
    "Version {}": "Version {}", "up to date": "aktuell", "Update to {} available": "Update auf {} verfügbar",
    "The web page does not answer at the moment. What you see may be out of date.":
        "Die Webseite antwortet gerade nicht. Was du siehst, kann veraltet sein.",
    "The name or the password is wrong.": "Der Name oder das Passwort ist falsch.",
    "Too many wrong passwords. Wait {} seconds.": "Zu viele falsche Passwörter. Warte {} Sekunden.",
    "This sign-in has expired. Please start again.": "Diese Anmeldung ist abgelaufen. Bitte beginne noch einmal.",
    "GitHub has not confirmed the sign-in.": "GitHub hat die Anmeldung nicht bestätigt.",
    "GitHub has not confirmed the sign-in. The log of the web page says why.":
        "GitHub hat die Anmeldung nicht bestätigt. Der Grund steht im Log der Webseite.",
    "The GitHub account {} may not sign in here. Its number is {}.":
        "Das GitHub-Konto {} darf sich hier nicht anmelden. Seine Nummer ist {}.",
}


class Frame:
    """What all pages have in common, and the page for signing in, which needs no database."""

    def __init__(self, language: str, person: str = "", stars: int | None = None) -> None:
        self.language, self._person, self._stars = language, person, stars

    def _t(self, text: str, *values: object) -> str:
        """A text of this file in the language of the reader. ``values`` are escaped."""
        shown = _GERMAN.get(text, text) if self.language == "de" else text
        return _e(shown).format(*(_e(str(value)) for value in values))

    def html(self, title: str, body: str, refresh: int = 0, signed_in: bool = True, tab: str = "",
             live: bool = True) -> str:
        """``refresh``: seconds until a browser without scripts loads the page again, 0: never.

        ``signed_in``: whether it is for people who may see everything. Only they get tabs, the version and news.
        ``tab``: address of the tab to which the page belongs. ``live``: whether it updates itself.
        """
        again = f'<noscript><meta http-equiv="refresh" content="{refresh}"></noscript>' if refresh else ""
        if signed_in and live:
            again += '<script src="/web.js" defer></script>'
        text = self._t("The web page does not answer at the moment. What you see may be out of date.")
        stale = f'<p id="stale" class="bad" role="status" data-text="⚠ {text}"></p>' if signed_in else ""
        current = ' aria-current="true"'
        tabs = "".join(
            f'<a href="{address}"{current if address == tab else ""}>{self._t(name)}</a>'
            for address, name in self._tabs().items())
        links = f"<nav>{tabs}</nav>" if signed_in else ""
        person = (f'<form class="person" method="post" action="/sign-out"><span class="quiet">{_e(self._person)}</span>'
                  f'<button>{self._t("Sign out")}</button></form>') if self._person else ""
        brand = ('<div class="brand"><img src="/logo.png" alt="" width="40" height="40"><div><strong>ClawDigger</strong>'
                 f'{self._version()}</div></div>') if signed_in else ""
        header = f'<header>{brand}<div class="corner">{self._project()}{person}</div>{links}</header>'
        return (
            f'<!DOCTYPE html><html lang="{self.language}"><head><meta charset="utf-8">{again}'
            '<meta name="viewport" content="width=device-width, initial-scale=1">'
            f'<title>{title} - ClawDigger</title><link rel="stylesheet" href="/web.css">'
            f'<link rel="icon" type="image/png" href="/logo.png"></head><body>{header}{stale}<main>{body}</main></body></html>')

    def _tabs(self) -> dict[str, str]:
        return _TABS

    def _version(self) -> str:
        """Nothing for people who have not signed in, because it would tell them which holes are still open."""
        return ""

    def _project(self) -> str:
        """Links to the project itself. @relation(REV-059, scope=function)"""
        stars = "" if self._stars is None else (
            f'<a href="{project.REPOSITORY}/stargazers" aria-label="{self._t("{} stars", self._stars)}">'
            f'★ {self._number(self._stars)}</a>')
        links = (f'<a href="{project.REPOSITORY}" aria-label="{self._t("ClawDigger on GitHub")}">{_GITHUB_LOGO}GitHub</a>'
                 f'{stars}<a href="{project.PAGES}">Pages</a><a href="{project.SPONSOR}">♥ {self._t("Sponsor")}</a>')
        return f'<div class="project">{links}</div>'

    def _number(self, value: float, digits: int = 0) -> str:
        text = f"{value:,.{digits}f}"
        return text.translate(str.maketrans(",.", ".,")) if self.language == "de" else text

    def sign_in(self, ways: SignIn, error: SignInError | None = None) -> str:
        """@relation(REV-057, scope=function)"""
        title = self._t("Sign in")
        parts = ['<div class="card box"><img src="/logo.png" alt="" width="112" height="112"><h1>ClawDigger</h1>']
        if error:
            parts.append(f'<p class="alert" role="alert">{self._t(str(error), *error.values)}</p>')
        if ways.has_password:
            parts.append(
                '<form method="post" action="/sign-in">'
                f'<label>{self._t("Name")}<input name="name" autocomplete="username" autocapitalize="none" required '
                f'autofocus></label><label>{self._t("Password")}<input name="password" type="password" '
                f'autocomplete="current-password" required></label><button class="main">{title}</button></form>')
        if ways.has_password and ways.github:
            parts.append(f'<div class="or">{self._t("or")}</div>')
        if ways.github:
            # With the whole address, because GitHub sends the browser back there, and cookies belong to one name.
            parts.append(f'<a class="button github" href="{_e(ways.address)}{signin.START}">{_GITHUB_LOGO}'
                         f'{self._t("Sign in with GitHub")}</a>')
        parts.append("</div>")
        return self.html(title, "".join(parts), signed_in=False)


class Page(Frame):
    """Builds the pages for one request."""

    def __init__(self, settings: Settings, store: Store, language: str, now: float, person: str = "",
                 stars: int | None = None, newest: str | None = None) -> None:
        super().__init__(language, person, stars)
        self._newest = newest
        self._settings, self._store, self._now = settings, store, now
        self._control = Control(settings.control)
        self._repositories = Repositories(settings, self._control)
        self._keys = Keys(settings.keys)

    def _tabs(self) -> dict[str, str]:
        return _TABS | ({_KEYS: "Access keys"} if self._keys.possible else {})

    def _version(self) -> str:
        """@relation(REV-091, scope=function)"""
        own = version("clawdigger")
        newer = project.is_newer(self._newest, own)
        shown = f'<span class="quiet">{self._t("Version {}", own)}{"" if newer is not False else " · " + self._t("up to date")}</span>'
        if newer:
            shown += (f'<a class="update" href="{project.REPOSITORY}/releases/tag/v{self._newest}">'
                      f'{self._t("Update to {} available", self._newest)}</a>')
        return f'<div class="version">{shown}</div>'

    def _dollars(self, value: float) -> str:
        return f"{self._number(value, 2)} $"

    def _time(self, at: float) -> str:
        shown = datetime.fromtimestamp(at)
        if shown.date() == datetime.fromtimestamp(self._now).date():
            return f"{shown:%H:%M}"
        return f"{shown:%d.%m.%Y %H:%M}" if self.language == "de" else f"{shown:%Y-%m-%d %H:%M}"

    def missing(self) -> str:
        text = self._t("This page does not exist.")
        return self.html(text, f"<h1>{text}</h1>")

    # Overview ------------------------------------------------------------

    def overview(self, before: int | None) -> str:
        parts = [f"<h1>{self._t('Overview')}</h1>"]
        if before is None:
            parts += [self._life(), self._paused(), f"<h2>{self._t('Limits')}</h2>", self._limits(),
                      f"<h2>{self._t('Queue')}</h2>", self._queue()]
        parts += [f"<h2>{self._t('Reviews')}</h2>", self._reviews(before, "/")]
        return self.html(self._t("Overview"), "".join(parts), refresh=0 if before is not None else 5 if self._control.starts() else 60,
                         tab="/")

    def _life(self) -> str:
        last = self._store.last_sign_of_life("poll")
        if last is None:
            return f'<p class="quiet">{self._t("The service has not asked GitHub yet.")}</p>'
        if not self._store.is_alive(self._now, self._settings.poll_seconds):
            text = self._t("The service does not answer. It was last active at {}.", self._time(last))
            return f'<p class="bad">⚠ {text}</p>'
        return f'<p class="quiet">{self._t("The service was last active at {}.", self._time(last))}</p>'

    def _paused(self) -> str:
        names = [name for name in self._repositories.active() if self._control.paused_since(name) is not None]
        links = ", ".join(f'<a href="{_address(name)}">{_e(name)}</a>' for name in names)
        return f"<p>⏸ {self._t('Paused:')} {links}</p>" if names else ""

    def _limits(self) -> str:
        cards = []
        for window in limits.windows(self._settings.limits, self._store.spent(), self._now):
            until = self._t("not begun")
            if window.resets_at:
                until = f'{self._t("resets {}", self._time(window.resets_at))} <span class="line">{self._left(window)}</span>'
            share = 100 * min(1.0, window.used / window.limit)
            of = self._t("{} of {}", self._dollars(window.used), self._dollars(window.limit))
            cards.append(
                f'<div class="card"><div class="quiet">{self._t(window.name)}</div><div class="number">{of}</div>'
                '<svg class="meter" viewBox="0 0 100 8" preserveAspectRatio="none" aria-hidden="true">'
                f'<rect class="track" width="100" height="8"/><rect class="used" width="{share:.1f}" height="8"/></svg>'
                f'<div class="quiet">{until}</div></div>')
        return f'<div class="cards">{"".join(cards)}</div>'

    def _left(self, window: limits.Window) -> str:
        """How long the window still lasts: for the month only the days of the calendar, until its last hours.

        @relation(REV-093, scope=function)
        """
        assert window.resets_at
        days = (datetime.fromtimestamp(window.resets_at).date() - datetime.fromtimestamp(self._now).date()).days
        if window.name == "month" and days:
            return self._t("(in {})", self._t("{} day" if days == 1 else "{} days", days))
        hours, minutes = divmod(max(1, math.ceil((window.resets_at - self._now) / 60)), 60)
        days, hours = divmod(hours, 24)
        parts = [(days, "d"), (hours, "h"), (minutes, "m")]
        while len(parts) > 1 and not parts[0][0]:
            del parts[0]
        return self._t("(in {})", " ".join(f"{value}{unit}" for value, unit in parts))

    def _queue(self) -> str:
        rows = []
        for job in self._store.queue():
            when = self._t("from {}", self._time(job.ready_at)) if job.state == "waiting" else ""
            rows.append([self._pull(job.id, job.repository, job.number, job.title), self._t(job.state),
                         " · ".join(filter(None, (when, _e(plain(job.reason))))) + self._start(job)])
        if not rows:
            return f'<p class="quiet">{self._t("Nothing is waiting.")}</p>'
        return self._table(("Pull request", "State", "Next step"), rows)

    def _start(self, job: Job) -> str:
        """The button, if it can start the review.

        @relation(REV-072, scope=function)
        """
        if (not can_start_now(vars(job), self._now) or job.repository not in self._repositories.active()
                or not self._control.possible or self._control.paused_since(job.repository) is not None):
            return ""
        if job.id in self._control.starts():
            return f'<p class="quiet">{self._t("The service has not taken the order yet.")}</p>'
        return f'<form class="switch" method="post" action="/jobs/{job.id}">{self._button("start", "Start now")}</form>'

    def _reviews(self, before: int | None, address: str, repository: str | None = None) -> str:
        found = self._store.finished(PAGE + 1, before, repository and (repository,))
        rows = []
        for row in found[:PAGE]:
            done = row["state"] == "done"
            result = self._t(row["state"]) + (f": {_e(plain(row['reason']))}" if row["reason"] else "")
            if done:
                count = self._t("{} finding" if row["findings"] == 1 else "{} findings", row["findings"])
                result = f"{self._verdict(row['verdict'])}<br>{count}"
            rows.append([self._pull(row["id"], row["repository"], row["number"], row["title"]), result,
                         self._number(row["lines"]) if done else "", self._dollars(row["dollars"]) if row["dollars"] else "",
                         self._time(row["at"])])
        if not rows:
            return f'<p class="quiet">{self._t("No reviews yet.")}</p>'
        older = (f'<p><a href="{address}?before={found[PAGE - 1]["id"]}">{self._t("Older")}</a></p>'
                 if len(found) > PAGE else "")
        return self._table(("Pull request", "Result", "Lines", "Cost", "Date"), rows, right=(2, 3, 4)) + older

    def _verdict(self, verdict: str) -> str:
        if verdict == "clear":
            return f'<span class="good">✓ {self._t("No blocking finding")}</span>'
        return f'<span class="bad">✗ {self._t("Blocking findings are open")}</span>'

    def _pull(self, job: int, repository: str, number: int, title: str) -> str:
        if not number:
            return f'<a href="/jobs/{job}">{self._t("{}, whole repository", repository)}</a>'
        return f'<a href="/jobs/{job}">{_e(repository)}#{number}</a><br>{_e(title)}'

    def _table(self, heads: Sequence[str], rows: Iterable[Sequence[str]], right: tuple[int, ...] = ()) -> str:
        def cell(tag: str, number: int, text: str) -> str:
            name = ' class="right"' if number in right else ' class="title"' if number == 0 else ""
            return f"<{tag}{name}>{text}</{tag}>"

        head = "".join(cell("th", n, self._t(text)) for n, text in enumerate(heads))
        body = "".join("<tr>" + "".join(cell("td", n, text) for n, text in enumerate(row)) + "</tr>" for row in rows)
        return f'<div class="wide"><table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table></div>'

    # Repositories ----------------------------------------------------------

    def _first_day(self) -> float:
        """Begin of the days that also the page with the consumption shows."""
        today = datetime.fromtimestamp(self._now).replace(hour=0, minute=0, second=0, microsecond=0)
        return (today - timedelta(days=DAYS - 1)).timestamp()

    def _state(self, repository: str) -> str:
        if repository not in self._repositories.active():
            return f'<span class="quiet line">○ {self._t("not activated")}</span>'
        found = self._control.found()
        if found.branches is not None and not found.has(repository):
            return f'<span class="bad">⚠ {self._t("The GitHub App is not installed here.")}</span>'
        since = self._control.paused_since(repository)
        if since is None:
            return f'<span class="good">✓ {self._t("active")}</span>'
        return f'<span class="line">⏸ {self._t("paused since {}", self._time(since))}</span>'

    def repositories(self) -> str:
        """@relation(REV-048, REV-085, scope=function)"""
        totals = self._store.totals(self._first_day())
        rows = [[(f'{_e(name)}<br><a href="{_address(name)}" aria-label="{self._t("Details")}: {_e(name)}">'
                 f'{self._t("Details")}</a>'), self._state(name) + self._activate(name), *(value for _, value in self._figures(totals.get(name)))]
                for name in (*self._repositories.active(), *self._repositories.inactive())]
        title = self._t("Repositories")
        heads = ("Repository", "State", *(head for head, _ in self._figures(None)))
        return self.html(title, f"<h1>{title}</h1>{self._search()}" + self._table(heads, rows, right=(2, 3, 4, 5)),
                         refresh=5 if self._control.is_searching else 0, tab="/repositories")

    def _search(self) -> str:
        """How old the list is, and the button for a new one. @relation(REV-085, scope=function)"""
        if not self._control.possible:
            return ""
        found = self._control.found()
        parts = [f"""<p class="quiet">{self._t("Repositories in which you install the GitHub App appear here by themselves. "
                                               "They cost nothing and get no comments until you activate them. Then "
                                               "new pull requests are reviewed there.")}</p>"""]
        if found.error:
            parts.append(f'<p class="bad">⚠ {self._t("The list could not be updated: {}", found.error)}</p>')
        age = self._t("Last update of the list: {}.", self._time(found.at)) if found.at else ""
        button = (f'<span>{self._t("The service asks GitHub for the list.")}</span>' if self._control.is_searching
                  else self._button("search", "Update the list"))
        parts.append(f'<form class="switch" method="post" action="/repositories">{button}<span class="quiet">{age}</span></form>')
        return "".join(parts)

    def _activate(self, name: str) -> str:
        """The button for one that is not active. @relation(REV-086, scope=function)"""
        if name in self._repositories.active() or not self._control.possible:
            return ""
        return f'<form class="switch" method="post" action="{_address(name)}">{self._button("activate", "Activate")}</form>'

    def _figures(self, row: Mapping[str, Any] | None) -> list[tuple[str, str]]:
        """Name and value of what ``Store.totals`` knows about a repository."""
        reviews, pulls, recent, dollars = (row[key] if row else 0 for key in ("reviews", "pulls", "recent", "dollars"))
        return [("Reviews", self._number(reviews)), ("Pull requests", self._number(pulls)),
                (self._t("Cost, last {} days", DAYS), self._dollars(recent)), ("Cost in total", self._dollars(dollars))]

    def repository(self, name: str, before: int | None) -> str:
        """@relation(REV-048, REV-049, REV-086, scope=function)"""
        active = name in self._repositories.active()
        parts = [f'<h1>{_e(name)}</h1><p><a href="{_e(self._settings.url)}/{quote(name)}">GitHub</a></p>']
        if before is None:
            figures = self._figures(self._store.totals(self._first_day()).get(name))
            parts += [self._switch(name) if active else self._inactive(name), self._facts(figures)]
            if active:
                parts += [f"<h2>{self._t('Settings of the repository')}</h2>", self._setup(name),
                          f"<h2>{self._t('Whole repository')}</h2>", self._whole(name)]
            parts += [f"<h2>{self._t('Commands')}</h2>", self._commands(name)]
        parts += [f"<h2>{self._t('Reviews')}</h2>", self._reviews(before, _address(name), name)]
        # In a browser without scripts, only loading it again can show what the service has done.
        # An offer changes nothing by itself, and loading it again would undo what somebody is just choosing.
        job = self._store.open_whole(name)
        busy = before is None and (job and job.state != "offered" or self._control.order(name))
        soon = before is None and active and self._control.possible and (
            self._control.order(name) or self._control.setup(name) is None and job is None)
        return self.html(_e(name), "".join(parts), refresh=5 if soon else 60 if busy else 0, tab="/repositories")

    def _inactive(self, name: str) -> str:
        """@relation(REV-086, scope=function)"""
        text = self._t("The service does nothing here. Once you activate the repository, it reviews new pull requests within "
                       "your limits, obeys commands and writes both into the pull requests. If {} is missing, it opens a "
                       "pull request for it. Pull requests that are open already are only reviewed after a command.",
                       REPO_FILE)
        if not self._control.possible:
            return f"<p>{self._state(name)}</p>"
        return (f'<p>{self._state(name)}</p><p class="quiet">{text}</p><form class="switch" method="post" '
                f'action="{_address(name)}">{self._button("activate", "Activate")}'
                f'{self._button("quiet", "Activate, but write nothing on GitHub")}</form>')

    def _setup(self, name: str) -> str:
        """@relation(REV-087, scope=function)"""
        setup = self._control.setup(name)
        if setup is None:
            return f'<p class="quiet">{self._t("The service looks for {} in a moment.", REPO_FILE)}</p>'
        if setup.exists:
            address = _e(f"{self._settings.url}/{quote(name)}/blob/HEAD/{REPO_FILE}")
            return f'<p><a href="{address}">{self._t("{} exists.", REPO_FILE)}</a></p>'
        if setup.pull.startswith("https://"):
            return (f'<p>{self._t("The service has opened a pull request that adds {}:", REPO_FILE)} '
                    f'<a href="{_e(setup.pull)}">{_e(setup.pull)}</a></p>')
        refused = (f'<p class="quiet">{self._t("The service could not open a pull request for it: {}", setup.refused)}</p>'
                   if setup.refused else "")
        branch = (self._control.found().branches or {}).get(name, "HEAD")
        return (f'<p>{self._t("There is no {}, so the defaults hold.", REPO_FILE)}</p>{refused}'
                f'<p><a class="button" href="{_e(starter.link(self._settings.url, name, branch))}">'
                f'{self._t("Create the file on GitHub")}</a></p><details><summary>{self._t("Content to copy")}</summary>'
                f'<div class="wide"><pre>{_e(starter.TEXT)}</pre></div></details>')

    def _button(self, value: str, text: str) -> str:
        return f'<button name="action" value="{value}">{self._t(text)}</button>'

    def _whole(self, name: str) -> str:
        """@relation(REV-052, PROP-017, scope=function)"""
        if not self._control.possible:
            return f'<p class="quiet">{self._t("None.")}</p>'
        if order := self._control.order(name):
            return "<p>" + self._t("The service counts the files. The estimate appears here in a moment."
                                   if order in ("standard", "deep") else "The service has not taken the order yet.") + "</p>"
        form = f'<form class="switch" method="post" action="{_address(name)}">{{}}</form>'
        job = self._store.open_whole(name)
        if job is None:
            text = self._t("Reviews all files as they are now. First you see what it will probably cost, and it only "
                           "starts when you confirm that.") + " " + self._t(
                "The result also becomes an issue on GitHub. What could be a security hole is not in it, but in a private "
                "draft of a security advisory, or only here if GitHub does not allow one."
                if self._repositories.publishes(name) else
                "The result only stands here, because the service writes nothing on GitHub for this repository.")
            return (f'<p class="quiet">{text}</p>'
                    + form.format(self._button("standard", "Standard") + self._button("deep", "Deep")) + self._last(name))
        count = self._store.parts(job)
        if job.state == "offered":
            facts = self._t("{} lines in {} parts, commit {}, {}", self._number(count["lines"] or 0), count["total"],
                            job.head[:12], "Deep" if job.deep else "Standard")
            text = self._t("It uses the same limits as the reviews of pull requests. If they are used up, it waits "
                           "between two parts and goes on by itself. Reviews of pull requests come first, but then also "
                           "have to wait for the limits.")
            half = self._t("or {} with the Batch API", self._dollars(job.estimate * BATCH_SHARE))
            return (f'<p><span class="number">{self._t("About {}", self._dollars(job.estimate))}</span> {half}</p>'
                    f'<p>{facts}</p><form method="post" action="{_address(name)}">{self._start_whole(job)}</form>'
                    f'<p class="quiet">{text}</p>{self._limits()}')
        when = f" {self._t('from {}', self._time(job.ready_at))}" if job.state == "waiting" else ""
        result = self._store.whole_result(job)
        state = self._t(job.state) + when
        if job.state == "waiting" and not (job.reason or job.model) and job.ready_at > self._now:
            state = self._t("Starts at {}", self._time(job.ready_at))
        if result["batch"] and job.state != "batch":
            state += f", {self._t('with the Batch API')}"
        if result["finish_by"]:
            state += f", {self._t('finished by about {}', self._time(result['finish_by']))}"
        reason = f": {_e(plain(job.reason))}" if job.reason else ""
        so_far = self._t("{} of {} parts are finished, {} of about {}.", count["done"], count["total"],
                         self._dollars(self._store.cost(job)), self._dollars(job.estimate))
        buttons = [] if result["ended"] else [self._button(f"stop-{job.id}", "Stop")]
        if job.model:  # otherwise nothing has begun, and both would do the same
            buttons += [self._button(f"abort-{job.id}", "Stop at once"), self._about_stopping()]
        stop = form.format("".join(buttons)) if count["open"] else ""
        return f'<p>{state}{reason}</p><p>{so_far}</p>{stop}'

    def _about_stopping(self) -> str:
        """Shows itself under the mouse and with the keyboard focus, which a touch also gives. @relation(REV-076, scope=function)"""
        rows = [("Stop", ("No new part begins. Parts that have begun are still finished, which goes on to cost money and can "
                          "take hours with the Batch API.")),
                ("Stop at once", ("Parts that have begun are given up, too. What they have cost is lost. Waiting batches are "
                                  "taken back and only cost something if the model is already working on them."))]
        text = "".join(f"<span><strong>{self._t(name)}:</strong> {self._t(what)}</span>" for name, what in rows)
        return (f'<span class="info" tabindex="0" role="button" aria-label="{self._t("What is the difference?")}" '
                f'aria-describedby="about-stopping">ⓘ<span class="tip" role="tooltip" id="about-stopping">{text}'
                f'<span>{self._t("Finished parts become the result either way.")}</span></span></span>')

    def _start_whole(self, job: Job) -> str:
        """The Enter key presses the first button. That one does nothing outside of a dialog, so only a button that
        somebody chooses starts something.

        @relation(REV-073, REV-074, REV-075, scope=function)
        """
        return ('<button formmethod="dialog" hidden></button><label class="choice"><input type="checkbox" name="batch" value="on">'
                f'{self._t("Use the Batch API: half the price, but it takes many hours")}</label>'
                f'<div class="only-batch"><label class="choice">{self._t("Finished by about (optional)")}'
                '<input type="time" name="by"></label><p class="quiet">'
                + self._t("If batches would take too long for this time, the rest goes on without them. That costs more, at "
                          "most about as much as without the Batch API. The limits still hold.") + '</p></div>'
                f'<div class="switch">{self._button(f"start-{job.id}", "Start")}'
                f'{self._button(f"stop-{job.id}", "Do not start")}</div>'
                f'<details><summary class="button">{self._t("Start scheduled")}</summary><div class="switch">'
                f'<input type="time" name="at" value="{self._settings.whole_start}" required '
                f'aria-label="{self._t("Start scheduled")}">'
                f'{self._button(f"later-{job.id}", "Start at this time")}</div>'
                f'<p class="quiet">{self._t("The review starts when this time comes next, and reviews the commit named above.")}'
                '</p></details>')

    def _last(self, name: str) -> str:
        job: Job | None = self._store.latest_job(name, 0)
        if job is None:
            return ""
        reason = f": {_e(plain(job.reason))}" if job.reason else ""
        return (f'<p>{self._t("Last time:")} <a href="/jobs/{job.id}">{self._time(job.created)}</a>, '
                f'{self._t(job.state)}{reason}</p>')

    def _switch(self, name: str) -> str:
        if not self._control.possible:
            text = self._t("Pausing is not possible, because the web page cannot write to the volume control. See the installation guide.")
            return f'<p>{self._state(name)}</p><p class="quiet">{text}</p>'
        paused = self._control.paused_since(name) is not None
        text = self._t("Nothing new is reviewed here. New pull requests and commands get a comment that says so. When "
                       "the pause ends, the reviews that were left out in open pull requests start by themselves.")
        return (f'<form class="switch" method="post" action="{_address(name)}"><span>{self._state(name)}</span>'
                f'{self._button("end", "End the pause") if paused else self._button("pause", "Pause")}'
                + ("" if self._repositories.is_fixed(name) else self._button("deactivate", "Deactivate")) + "</form>"
                + ("" if self._repositories.publishes(name) else
                   f'<p class="quiet">{self._t("Results only stand on this page, nothing is written on GitHub.")}</p>')
                + (f'<p class="quiet">{text}</p>' if paused else ""))

    def _commands(self, name: str) -> str:
        groups: dict[tuple[str, str], tuple[set[int], dict[str, tuple[int, float]]]] = {}
        for run in self._store.runs(name):
            runs, models = groups.setdefault((run.command, run.author), (set(), {}))
            runs.add(run.number)
            if run.model:
                count, dollars = models.get(run.model, (0, 0.0))
                models[run.model] = count + 1, dollars + run.dollars
        if not groups:
            return f'<p class="quiet">{self._t("Nothing has run yet.")}</p>'
        known = {"": self._t("automatic review"), "whole": self._t("whole repository"),
                 "whole deep": self._t("whole repository, deep")}
        rows = []
        for (command, author), (runs, models) in sorted(
                groups.items(), key=lambda group: (-sum(cost for _, cost in group[1][1].values()), group[0])):
            who = (self._t(author) if author == WEB_PAGE else _e(author)) or self._t("ClawDigger" if not command else "web page" if command in known else "not recorded")
            used = [f'<span class="line">{_e(model)}: {self._number(count)} ×, {self._dollars(cost)}</span>'
                    for model, (count, cost) in sorted(models.items(), key=lambda item: -item[1][1])]
            rows.append([known.get(command) or f"<code>{_e(command)}</code>", who,
                         self._number(len(runs)), "<br>".join(used) or self._t("none"),
                         self._dollars(sum(cost for _, cost in models.values()))])
        return self._table(("Command", "Started by", "Times", "Models", "Cost"), rows, right=(2, 4))

    # One review ----------------------------------------------------------

    def job(self, number: int) -> str | None:
        job = self._store.job(number)
        if job is None:
            return None
        where = f"{self._settings.url}/{quote(job.repository)}"
        if job.number:
            name = f"{_e(job.repository)}#{job.number}"
            parts = [f'<h1>{_e(job.title)}</h1><p><a href="{_e(where)}/pull/{job.number}">{name}</a></p>']
        else:
            name = self._t("{}, whole repository", job.repository)
            parts = [f'<h1>{name}</h1><p><a href="{_address(job.repository)}">{_e(job.repository)}</a></p>']
        review = self._store.review(number)
        if review is None:
            reason = f": {_e(plain(job.reason))}" if job.reason else ""
            when = f" {self._t('from {}', self._time(job.ready_at))}" if job.state == "waiting" else ""
            parts.append(f"<p>{self._t(job.state)}{when}{reason}</p>{self._start(job)}")
            return self.html(name, "".join(parts), refresh=60 if job.state in ("waiting", "running", "batch") else 0,
                             tab="/")
        data = json.loads(review["data"])
        usage = data["usage"]
        parts += [
            f"<p>{self._verdict(data['verdict'])}</p>",
            self._facts([
                ("Cost", self._dollars(review["dollars"])), ("Lines", self._number(review["lines"])),
                ("Input tokens", self._number(usage["input"] + usage["cache_write"] + usage["cache_read"])),
                ("of them from the cache", self._number(usage["cache_read"])),
                ("Output tokens", self._number(usage["output"])), ("Model", _e(review["model"])),
                ("Commit", f"<code>{_e(job.head[:12])}</code>"), ("Date", self._time(review["at"])),
                *([("Parts", self._t("{} of {}", *data["parts"].values())
                   + (f" ({_e(data['ended'])})" if data.get("ended") else ""))] if "parts" in data else [])]),
        ]
        if not job.number:
            parts.append(self._on_github(job, where))
        blob = f"{where}/blob/{quote(job.head)}"
        for title, kind in (("Findings", "defect"), ("Clean code", "clean_code")):
            chosen = [self._finding(found, blob, not job.number and confidential(found)) for found in data["findings"] if found["kind"] == kind]
            none = f'<p class="quiet">{self._t("None.")}</p>'
            parts.append(f"<h2>{self._t(title)}</h2>" + ("".join(chosen) or none))
        if data.get("fixed"):
            rows = [[f"{_e(item['finding']['title'])}<br>{self._place(item['finding'], blob)}", _text(item["reason"])]
                    for item in data["fixed"]]
            parts.append(f"<h2>{self._t('Fixed since the last review')}</h2>" + self._table(("Finding", "Reason"), rows))
        if data.get("requirements"):
            tree = _e("\n".join(data["requirements"]))
            parts.append(f'<h2>{self._t("Requirements")}</h2><div class="wide"><pre>{tree}</pre></div>')
        if data["dropped"]:
            rows = [[f"{_e(item['finding']['title'])}<br>{self._place(item['finding'], blob)}", _text(item["reason"])]
                    for item in data["dropped"]]
            parts.append(f"<h2>{self._t('Left out')}</h2>" + self._table(("Finding", "Reason"), rows))
        if data.get("left_out"):
            paths = _e("\n".join(data["left_out"]))
            parts.append(f'<h2>{self._t("Not reviewed, too large")}</h2><div class="wide"><pre>{paths}</pre></div>')
        parts.append(f"<h2>{self._t('Static analysers')}</h2>" + self._analysers(data["reports"], blob))
        return self.html(name, "".join(parts), tab="/")

    def _on_github(self, job: Job, where: str) -> str:
        """Where the findings of a whole repository stand. @relation(REV-053, scope=function)"""
        post = self._store.post(job.id)
        if post is None:
            return ""
        stands = self._store.whole_result(job)
        links = []
        if stands["issue"]:
            links.append(f'<a href="{_e(where)}/issues/{stands["issue"]}">{self._t("Issue {}", stands["issue"])}</a>')
        if stands["advisory"].startswith("https://"):
            links.append(f'<a href="{_e(stands["advisory"])}">{self._t("Draft of a security advisory")}</a>')
        if post["state"] == "waiting":
            links.append(self._t("is being written") + (f": {_e(post['reason'])}" if post["reason"] else ""))
        elif post["state"] != "done":
            links.append(f"{self._t('could not be written')}: {_e(post['reason'])}")
        refused = f"<p>{self._t('Confidential findings only stand here: {}', stands['refused'])}</p>" if stands["refused"] else ""
        return f"<p>{self._t('On GitHub')}: {', '.join(links)}</p>{refused}"

    def _facts(self, facts: Iterable[tuple[str, str]]) -> str:
        return ('<div class="wide"><table><tbody>'
                + "".join(f"<tr><th>{self._t(name)}</th><td>{value}</td></tr>" for name, value in facts)
                + "</tbody></table></div>")

    def _place(self, found: dict[str, Any], blob: str) -> str:
        path = found["path"].encode("utf-8", "surrogateescape")
        return (f'<a href="{_e(blob)}/{quote(path)}#L{int(found["line"])}">'
                f'{_e(found["path"])}:{int(found["line"])}</a>')

    def _finding(self, found: dict[str, Any], blob: str, secret: bool = False) -> str:
        level = f"{self._t(found['severity'])}: " if found["kind"] == "defect" else ""
        rule = f' <span class="quiet">{_e(found["rule"])}</span>' if found["rule"] else ""
        if secret:
            rule += f' <span class="quiet">({self._t("confidential")})</span>'
        source = (f'<p class="quiet">{self._t("First reported by {}.", found["analyser"])}</p>'
                  if found["analyser"] else "")
        if found.get("origin"):
            source += f'<p class="quiet">{self._t("Stands since job {}.", found["origin"]["job"])}</p>'
        return (f'<div class="card finding"><h3>{level}{_text(found["title"])}</h3>'
                f'{self._place(found, blob)}{rule}<p>{_text(found["text"])}</p>{source}</div>')

    def _analysers(self, reports: list[dict[str, Any]], blob: str) -> str:
        if not reports:
            return f'<p class="quiet">{self._t("None.")}</p>'
        shown = self._table(("Analyser", "State", "Files", "Messages"), [
            [_e(report["tool"]), self._t(report["state"]) if report["state"] in _GERMAN else _e(report["state"]),
             self._number(report["files"]), self._number(len(report["messages"]))] for report in reports], right=(2, 3))
        messages = [message for report in reports for message in report["messages"]]
        if not messages:
            return shown
        return f"{shown}<h2>{self._t('Messages')}</h2>" + self._table(("Files", "Analyser", "Messages"), [
            [self._place(message, blob), f"{_e(message['tool'])}<br>{_e(message['rule'])}", _e(message["text"])]
            for message in messages])

    # Access keys -----------------------------------------------------------

    def access_keys(self, error: bool = False) -> str | None:
        """Without the volume, the installation has no API. With an error the page does not update itself, because the
        message would vanish then. @relation(REV-095, scope=function)
        """
        if not self._keys.possible:
            return None
        title = self._t("Access keys")
        text = self._t("Programs and language models use them to read reviews, repositories and consumption over the API and "
                       "the MCP server. A key can change nothing.")
        parts = [f'<h1>{title}</h1><p class="quiet">{text}</p>']
        if not self._person:
            text = self._t("There are only access keys if the web page has a sign-in. See the installation guide.")
            return self.html(title, f"{parts[0]}<p>{text}</p>", tab=_KEYS)
        if error:
            text = self._t("Give a name, a number of days up to {} and at least one repository.", MAX_DAYS)
            parts.append(f'<p class="alert" role="alert">{text}</p>')
        rows = [self._access_key(key) for key in self._keys.all()]
        parts.append(self._table(("Name", "Repositories", "May", "Created", "Ends", ""), rows) if rows
                     else f'<p class="quiet">{self._t("None.")}</p>')
        return self.html(title, "".join(parts) + self._new_key(), tab=_KEYS, live=not error)

    def _access_key(self, key: Key) -> list[str]:
        ends = self._time(key.until)
        if not is_valid(key, self._settings, self._control, self._now):
            ends += f'<br><span class="bad">{self._t("no longer valid")}</span>'
        return [_e(key.name), self._t("all") if key.repositories is None else "<br>".join(map(_e, key.repositories)),
                ", ".join(self._t(right) for right in key.rights),
                self._t("{} by {}", self._time(key.created), key.creator.name), ends,
                f'<form method="post" action="{_KEYS}">{self._button(f"revoke-{key.id}", "Revoke")}</form>']

    def _new_key(self) -> str:
        names = "".join(f'<label class="choice"><input type="checkbox" name="repository" value="{_e(name)}">{_e(name)}</label>'
                        for name in self._repositories.active())
        text = self._t("Without this, a key only learns that there are findings that could be security holes. A language "
                       "model that reads them sends them to its provider.")
        return (f'<h2>{self._t("New access key")}</h2><form class="key" method="post" action="{_KEYS}">'
                f'<label class="field">{self._t("Name")}<input name="name" maxlength="{MAX_NAME}" autocomplete="off" required></label>'
                f'<label class="field">{self._t("Valid for how many days")}<input name="days" type="number" min="1" '
                f'max="{MAX_DAYS}" value="{KEY_DAYS}" required></label>'
                f'<fieldset><legend>{self._t("Repositories")}</legend><label class="choice"><input type="checkbox" name="all" '
                f'value="on" checked>{self._t("All repositories, also later ones")}</label><div class="only-some">{names}</div>'
                f'</fieldset><label class="choice"><input type="checkbox" name="{SECURITY}" value="on">'
                f'{self._t("May also read confidential findings")}</label><p class="quiet">{text}</p>'
                f'{self._button("create", "Create")}</form>')

    def created_key(self, secret: str) -> str:
        """The only page that ever shows the key. It does not update itself, because the key would vanish then."""
        title = self._t("New access key")
        return self.html(title, f'<h1>{title}</h1><p><strong>{self._t("Copy the key now. Nobody can see it again later.")}'
                                f'</strong></p><p class="secret"><code>{_e(secret)}</code></p>'
                                f'<p><a href="{_KEYS}">{self._t("Back to the access keys")}</a></p>', tab=_KEYS, live=False)

    # Consumption ---------------------------------------------------------

    def consumption(self) -> str:
        today = datetime.fromtimestamp(self._now).date()
        days = [today - timedelta(days=back) for back in range(DAYS - 1, -1, -1)]
        per_day: dict[date, float] = dict.fromkeys(days, 0.0)
        groups: dict[tuple[str, str], list[float]] = {}
        for row in self._store.spending(self._now - (DAYS + 1) * 24 * 3600):
            day = datetime.fromtimestamp(row["at"]).date()
            if day not in per_day:
                continue
            per_day[day] += row["dollars"]
            group = groups.setdefault((row["repository"], row["model"]), [0.0, 0.0, 0.0])
            for place, value in enumerate((row["read"], row["output"], row["dollars"])):
                group[place] += value
        title = self._t("Consumption")
        rows = [[_e(repository), _e(model), self._number(read), self._number(output), self._dollars(dollars)]
                for (repository, model), (read, output, dollars) in sorted(groups.items(), key=lambda g: -g[1][2])]
        rows.append([self._t("Total"), "", *(self._number(sum(g[n] for g in groups.values())) for n in (0, 1)),
                     self._dollars(sum(per_day.values()))])
        used = [[self._day(day), self._dollars(dollars)] for day, dollars in reversed(per_day.items()) if dollars]
        return self.html(title, "".join([
            f"<h1>{title}</h1>", f"<h2>{self._t('Cost per day, last {} days', DAYS)}</h2>",
            f'<div class="wide">{self._chart(per_day)}</div>',
            f"<h2>{self._t('Repository')}</h2>",
            self._table(("Repository", "Model", "Input tokens", "Output tokens", "Cost"), rows, right=(2, 3, 4)),
            f"<h2>{self._t('Day')}</h2>" + self._table(("Day", "Cost"), used, right=(1,)) if used else ""]), tab="/consumption")

    def _day(self, day: date) -> str:
        return f"{day:%d.%m.}" if self.language == "de" else f"{day:%b} {day.day}"

    def _chart(self, per_day: dict[date, float]) -> str:
        width, height, left, top, bottom = 960, 240, 64, 16, 32
        step = _step(max(per_day.values()))
        high = step
        while high < max(per_day.values()):
            high += step
        scale = (height - top - bottom) / high
        slot = (width - left - 16) / len(per_day)
        base = height - bottom
        parts = []
        for line in range(round(high / step) + 1):
            y = base - line * step * scale
            parts.append(f'<line class="grid" x1="{left}" x2="{width - 16}" y1="{y:.1f}" y2="{y:.1f}"/>'
                         f'<text x="{left - 8}" y="{y + 4:.1f}" text-anchor="end">{self._dollars(line * step)}</text>')
        for number, (day, dollars) in enumerate(per_day.items()):
            x, tall = left + number * slot, dollars * scale
            bar = ""
            if dollars:
                wide, tall = slot - 8, max(tall, 1.0)
                round_ = min(4.0, tall)
                bar = (f'<path class="bar" d="M{x + 4:.1f} {base}v{round_ - tall:.1f}q0 {-round_:.1f} {round_:.1f} {-round_:.1f}'
                       f'h{wide - 2 * round_:.1f}q{round_:.1f} 0 {round_:.1f} {round_:.1f}V{base}z"/>')
            parts.append(f'<g><rect class="hit" x="{x:.1f}" y="{top}" width="{slot:.1f}" height="{base - top}"/>{bar}'
                         f"<title>{self._day(day)}: {self._dollars(dollars)}</title></g>")
            if (len(per_day) - 1 - number) % 7 == 0:
                parts.append(f'<text x="{x + slot / 2:.1f}" y="{height - 10}" text-anchor="middle">{self._day(day)}</text>')
        return (f'<svg class="chart" viewBox="0 0 {width} {height}" role="img" '
                f'aria-label="{self._t("Cost per day, last {} days", DAYS)}">{"".join(parts)}</svg>')


def _address(repository: str) -> str:
    """The page of a repository. The settings only allow names without special characters."""
    return f"/repositories/{quote(repository)}"


def _next(clock_time: str, now: float) -> float:
    """When it is this time next, in the time zone of the page."""
    hour, minute = map(int, clock_time.split(":"))
    today = datetime.fromtimestamp(now).replace(hour=hour, minute=minute, second=0, microsecond=0)
    at = today.timestamp()
    return at if at > now else (today + timedelta(days=1)).timestamp()


def _order(body: bytes, now: float) -> str:
    """What a form of a repository asks for, as the service reads it, or nothing if it is not one of these forms.

    @relation(REV-052, REV-073, REV-074, REV-075, scope=function)
    """
    pairs = parse_qsl(body.decode("ascii", "replace"), keep_blank_values=True)
    fields = dict(pairs)
    action = fields.pop("action", "")
    if action in ("pause", "end", "standard", "deep", "activate", "quiet", "deactivate") and len(pairs) == 1:
        return action
    match = re.fullmatch(r"(start|later|stop|abort)-([0-9]{1,15})", action)
    if match is None or len(fields) + 1 != len(pairs) or not fields.keys() <= {"batch", "at", "by"}:
        return ""
    if match[1] in ("stop", "abort"):
        return f"{match[1]} {match[2]}"
    order, start = f"start {match[2]}", now
    batch, by = fields.get("batch") == "on", fields.get("by", "")
    if any(value and not re.fullmatch(r"([01][0-9]|2[0-3]):[0-5][0-9]", value) for value in (fields.get("at"), by)):
        return ""
    if match[1] == "later":
        if not fields.get("at"):
            return ""
        start = _next(fields["at"], now)
        order += f" {start:.0f}"
    # Without the check mark, the page does not show the second time.
    return order + (" batch" if batch else "") + (f" by={_next(by, start):.0f}" if batch and by else "")


def _step(high: float) -> float:
    """A round distance between the lines, so that there are at most five."""
    step = 0.1
    for factor in (2, 2.5, 2) * 5:
        if high <= 5 * step:
            break
        step *= factor
    return step


def _e(text: str) -> str:
    return escape(text, quote=True)


def _text(text: str) -> str:
    """Text of the model. Only `code` gets a form of its own."""
    return re.sub(r"`([^`\n]+)`", r"<code>\1</code>", _e(text))


def _is_german(header: str) -> bool:
    """Whether the browser wants German before English."""
    weights: dict[str, float] = {}
    for part in header.lower().split(","):
        name, _, weight = part.partition(";")
        match = re.fullmatch(r"q=([01](?:\.[0-9]{0,3})?)", "".join(weight.split()))
        # Without a weight it is 1. The first of equal ones wins, so a later one must be larger.
        value = float(match[1]) if match else 1.0
        language = re.split(r"[-_]", name.strip())[0]
        if language in ("de", "en") and value > weights.get(language, 0):
            weights.pop(language, None)
            weights[language] = value
    return max(weights, key=weights.__getitem__, default="en") == "de"


def known_host(header: str, names: tuple[str, ...]) -> bool:
    """Another name would let a web page of a stranger read this one (DNS rebinding)."""
    host = urlsplit(f"//{header}").hostname or ""
    if host == "localhost" or host in names:
        return True
    try:
        ipaddress.ip_address(host)
    except ValueError:
        return False
    return True


@dataclass(frozen=True)
class _NewKey:
    """What a person has chosen for an access key."""

    name: str
    days: int
    repositories: tuple[str, ...] | None
    rights: tuple[str, ...]


def _new_key(body: bytes, possible: Collection[str]) -> _NewKey | None:
    """``None`` if something is missing or unknown. ``possible``: the repositories on the form."""
    fields = parse_qs(body.decode("ascii", "replace"), keep_blank_values=True)
    name, days = (fields.get(key, [""])[0].strip() for key in ("name", "days"))
    names = None if "all" in fields else tuple(dict.fromkeys(fields.get("repository", ())))
    if (not name or len(name) > MAX_NAME or not name.isprintable() or not re.fullmatch(r"[0-9]{1,3}", days)
            or not 1 <= int(days) <= MAX_DAYS or names == () or not set(names or ()) <= set(possible)):
        return None
    return _NewKey(name, int(days), names, (SECURITY,) if SECURITY in fields else ())


def _state_of(database: Path, control: Path) -> list[tuple[str, int, int]]:
    """Differs once the service or a person has changed something. Without a file, it is as if it were empty."""
    found = [database, database.with_name(f"{database.name}-wal")]
    with contextlib.suppress(OSError):
        found += sorted(control.iterdir())
    state = []
    for file in found:
        with contextlib.suppress(OSError):
            facts = file.stat()
            state.append((file.name, facts.st_mtime_ns, facts.st_size))
    return state


def server(settings: Settings, address: tuple[str, int], clock: Callable[[], float] = time.time,
           ask: Send = send, stars: Callable[[], int | None] = lambda: None,
           newest: Callable[[], str | None] = lambda: None) -> ThreadingHTTPServer:
    """The server, not started yet. ``ask`` sends the questions to GitHub when somebody signs in."""
    ways = SignIn(settings, clock, ask)
    if not ways.needed:
        log.warning("the web page has no sign-in: everybody who reaches it can use it, see web.sign_in")
    style, script, logo = (files("clawdigger").joinpath(name).read_bytes() for name in ("web.css", "web.js", "logo.png"))
    path = settings.data / "clawdigger.sqlite3"
    control, keys = Control(settings.control), Keys(settings.keys)
    repositories = Repositories(settings, control)

    def pages() -> dict[str, str]:
        """The repositories by their address. Which there are can change at any time."""
        return {_address(name): name for name in (*repositories.active(), *repositories.inactive())}

    class Handler(BaseHTTPRequestHandler):
        timeout = 20
        server_version, sys_version = "ClawDigger", ""

        def _is_known(self) -> bool:
            try:
                known = known_host(self.headers.get("Host", ""), settings.web_names)
            except ValueError:
                known = False
            if not known:
                self._send(HTTPStatus.FORBIDDEN, "Unknown name. Add it to web.names in clawdigger.yml, "
                                                 "or use the IP address.", "text/plain")
            return known

        def do_POST(self) -> None:
            """Signs in or out, activates or pauses a repository or ends that, orders something for the review of all of
            it, starts a review that waits, or asks for a new list of repositories.

            @relation(REV-049, REV-050, REV-052, REV-072, REV-085, REV-086, scope=function)
            """
            if not self._is_known():
                return None
            # Browsers name the page that a form is from. Without this, any web page could send one.
            if self.headers.get("Origin", "").partition("://")[2].lower() != self.headers["Host"].lower():
                return self._send(HTTPStatus.FORBIDDEN, "This form is not from this page.", "text/plain")
            if self.path == "/sign-in" and ways.has_password:
                return self._sign_in_by_password()
            person = self._person()
            if ways.needed and not person:
                return self._go("/sign-in")
            if self.path == "/sign-out":
                ways.end(self._cookie(signin.SESSION))
                return self._go("/")
            if self.path == _KEYS and keys.possible:
                return self._change_keys()
            name = pages().get(self.path)
            job = re.fullmatch(r"/jobs/([0-9]{1,15})", self.path)
            if name is None and job is None and self.path != "/repositories":
                return self._send(HTTPStatus.NOT_FOUND, "This page does not exist.", "text/plain")
            length = self.headers.get("Content-Length", "")
            body = self.rfile.read(int(length)) if re.fullmatch(r"[0-9]{1,3}", length) else b""
            if job:
                return self._start(int(job[1]), body, person)
            if name is None:
                return self._search(body, person)
            order = _order(body, clock())
            fits = (order in ("activate", "quiet")) != (name in repositories.active())
            if not order or not fits or (order == "deactivate" and repositories.is_fixed(name)):
                return self._send(HTTPStatus.BAD_REQUEST, "Unknown action.", "text/plain")
            try:
                if order == "pause":
                    control.pause(name)
                elif order == "end":
                    control.end_pause(name)
                elif order == "deactivate":
                    control.deactivate(name)
                elif order in ("activate", "quiet"):
                    control.activate(name, PUBLISH if order == "activate" else QUIET)
                else:
                    control.give_order(name, order)
            except OSError as error:
                log.error("%s: %s", name, error)
                return self._send(HTTPStatus.INTERNAL_SERVER_ERROR, "This could not be saved. See the log.",
                                  "text/plain")
            log.info("%s: %s%s", name, signin.in_one_line(order), f" by {person}" if person else "")
            return self._go(self.path)

        def _change_keys(self) -> None:
            """@relation(REV-095, scope=function)"""
            creator = ways.creator(self._cookie(signin.SESSION))
            length = self.headers.get("Content-Length", "")
            body = self.rfile.read(int(length)) if re.fullmatch(r"[0-9]{1,5}", length) else b""
            action = parse_qs(body.decode("ascii", "replace")).get("action", [""])[0]
            if creator is None or not (action == "create" or action.startswith("revoke-")):
                return self._send(HTTPStatus.BAD_REQUEST, "Unknown action.", "text/plain")
            try:
                if action == "create":
                    return self._create_key(body, creator)
                if key := keys.revoke(action.removeprefix("revoke-")):
                    log.info("access key %s (%s) revoked by %s", key.id, key.name, creator.name)
            except OSError as error:
                log.error("access keys: %s", error)
                return self._send(HTTPStatus.INTERNAL_SERVER_ERROR, "This could not be saved. See the log.", "text/plain")
            return self._go(_KEYS)

        def _create_key(self, body: bytes, creator: Creator) -> None:
            wish = _new_key(body, repositories.active())
            if wish is None:
                return self._show(lambda page: page.access_keys(error=True), HTTPStatus.BAD_REQUEST)
            now = clock()
            key, secret = keys.create(wish.name, wish.rights, wish.repositories, creator, now,
                                      now + wish.days * 24 * 3600)
            log.info("access key %s (%s) created by %s", key.id, key.name, creator.name)
            return self._show(lambda page: page.created_key(secret))

        def _search(self, body: bytes, person: str) -> None:
            if body != b"action=search":
                return self._send(HTTPStatus.BAD_REQUEST, "Unknown action.", "text/plain")
            try:
                control.search()
            except OSError as error:
                log.error("the list of repositories: %s", error)
                return self._send(HTTPStatus.INTERNAL_SERVER_ERROR, "This could not be saved. See the log.", "text/plain")
            log.info("a new list of repositories is asked for%s", f" by {person}" if person else "")
            return self._go("/repositories")

        def _start(self, job: int, body: bytes, person: str) -> None:
            if body != b"action=start":
                return self._send(HTTPStatus.BAD_REQUEST, "Unknown action.", "text/plain")
            try:
                control.start(job, person)
            except OSError as error:
                log.error("job %d: %s", job, error)
                return self._send(HTTPStatus.INTERNAL_SERVER_ERROR, "This could not be saved. See the log.", "text/plain")
            log.info("job %d: start%s", job, f" by {person}" if person else "")
            return self._go("/")  # the queue, because a new job may replace this one

        def _cookie(self, name: str) -> str:
            return signin.from_cookies(self.headers.get("Cookie", ""), name)

        def _person(self) -> str:
            return ways.person(self._cookie(signin.SESSION))

        def _go(self, where: str, cookie: str = "") -> None:
            self._send(HTTPStatus.SEE_OTHER, "", "text/plain",
                       {"Location": where} | ({"Set-Cookie": cookie} if cookie else {}))

        def _language(self) -> str:
            return "de" if _is_german(self.headers.get("Accept-Language", "")) else "en"

        def _sign_in_by_password(self) -> None:
            length = self.headers.get("Content-Length", "")
            body = self.rfile.read(int(length)) if re.fullmatch(r"[0-9]{1,4}", length) else b""
            fields = parse_qs(body.decode("ascii", "replace"), keep_blank_values=True)
            name, password = (fields.get(key, [""])[0] for key in ("name", "password"))
            try:
                token = ways.by_password(name, password)
            except SignInError as error:
                return self._send(HTTPStatus.FORBIDDEN, Frame(self._language(), stars=stars()).sign_in(ways, error))
            # The browser says itself how it reaches the page, also behind a reverse proxy.
            encrypted = self.headers["Origin"].lower().startswith("https://")
            return self._go("/", signin.cookie(signin.SESSION, token, signin.LIFETIME, encrypted))

        def _sign_in_by_github(self) -> None:
            """@relation(REV-057, scope=function)"""
            assert ways.github
            where = urlsplit(self.path)
            encrypted = ways.address.startswith("https://")
            if where.path != signin.CALLBACK:
                address, started = ways.github.start()
                return self._go(address, signin.cookie(signin.STARTED, started, signin.STARTED_LIFETIME, encrypted))
            query = parse_qs(where.query)
            state, code = (query.get(key, [""])[0] for key in ("state", "code"))
            try:
                token = ways.begin(*ways.github.finish(self._cookie(signin.STARTED), state, code))
            except SignInError as error:
                return self._send(HTTPStatus.FORBIDDEN, Frame(self._language(), stars=stars()).sign_in(ways, error))
            return self._go("/", signin.cookie(signin.SESSION, token, signin.LIFETIME, encrypted))

        def do_GET(self) -> None:
            if not self._is_known():
                return None
            if self.path == "/web.css":
                return self._send(HTTPStatus.OK, style, "text/css")
            if self.path == "/web.js":
                return self._send(HTTPStatus.OK, script, "text/javascript")
            if self.path == "/logo.png":
                return self._send(HTTPStatus.OK, logo, "image/png", {"Cache-Control": "max-age=86400"})
            where = urlsplit(self.path).path
            if ways.github and where in (signin.START, signin.CALLBACK):
                return self._sign_in_by_github()
            if ways.needed and not self._person():
                if where != "/sign-in":
                    return self._go("/sign-in")
                return self._send(HTTPStatus.OK, Frame(self._language(), stars=stars()).sign_in(ways))
            if ways.needed and where == "/sign-in":
                return self._go("/")
            if where == "/events":
                return self._events()
            return self._show(self._content)

        def _show(self, content: Callable[[Page], str | None], status: HTTPStatus = HTTPStatus.OK) -> None:
            try:
                self._send(*self._page(content, status))
            except StoreError as error:
                self._send(HTTPStatus.SERVICE_UNAVAILABLE, f"{error}", "text/plain")
            except Exception:
                log.exception("the page %r failed", self.path.replace("\n", " "))
                self._send(HTTPStatus.INTERNAL_SERVER_ERROR, "This page failed. See the log.", "text/plain")

        def _events(self) -> None:
            """Says when something may have changed, and nothing about what. The browser then fetches the page.

            @relation(REV-092, scope=function)
            """
            self.send_response(HTTPStatus.OK)
            # nginx would otherwise keep the messages back.
            for name, value in (_HEADERS | {"Content-Type": "text/event-stream", "X-Accel-Buffering": "no"}).items():
                self.send_header(name, value)
            self.end_headers()
            told, at = None, 0.0
            while not ways.needed or self._person():
                state = _state_of(path, settings.control)
                if state != told or time.monotonic() - at >= AT_LEAST:
                    told, at = state, time.monotonic()
                    try:
                        self.wfile.write(b"data: changed\n\n")
                    except OSError:
                        return  # the browser has left
                time.sleep(LOOK)

        def _page(self, content: Callable[[Page], str | None], status: HTTPStatus) -> tuple[HTTPStatus, str]:
            store = Store.reading(path)
            try:
                page = Page(settings, store, self._language(), clock(), self._person(), stars(), newest())
                found = content(page)
                return (status, found) if found else (HTTPStatus.NOT_FOUND, page.missing())
            finally:
                store.close()

        def _content(self, page: Page) -> str | None:
            where = urlsplit(self.path)
            number = parse_qs(where.query).get("before", [""])[0]
            before = int(number) if re.fullmatch(r"[0-9]{1,15}", number) else None
            if where.path == "/":
                return page.overview(before)
            if where.path == "/repositories":
                return page.repositories()
            if name := pages().get(where.path):
                return page.repository(name, before)
            if where.path == "/consumption":
                return page.consumption()
            if where.path == _KEYS:
                return page.access_keys()
            if match := re.fullmatch(r"/jobs/([0-9]{1,15})", where.path):
                return page.job(int(match[1]))
            return None

        def _send(self, status: HTTPStatus, body: str | bytes, kind: str = "text/html",
                  more: dict[str, str] | None = None) -> None:
            data = body if isinstance(body, bytes) else body.encode("utf-8", "backslashreplace")
            self.send_response(status)
            for name, value in (_HEADERS | (more or {})).items():
                self.send_header(name, value)
            self.send_header("Content-Type", f"{kind}; charset=utf-8" if kind.startswith("text/") else kind)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *_args: object) -> None:
            """No line for every request."""

    return ThreadingHTTPServer(address, Handler)
