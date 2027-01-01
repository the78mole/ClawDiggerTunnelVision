"""Pages that show reviews, queue, repositories, consumption and limits. ``site.py`` serves them.

The web page runs in a process of its own that has no keys and no write access to the
database, only the secret with which people sign in through GitHub. It can only
activate or pause a repository, order a review of all of it and start a waiting review,
which the service then carries out, and create access tokens for the API. Titles and findings contain text of strangers, so
everything goes through ``_e`` and the page allows no scripts but the files web.js and copy.js.
"""

from __future__ import annotations

import ipaddress
import json
import logging
import math
import re
from collections.abc import Collection, Iterable, Mapping, Sequence
from datetime import date, datetime, timedelta
from html import escape
from importlib.metadata import version
from typing import Any
from urllib.parse import parse_qsl, quote, urlsplit

from clawdigger import limits, project, signin, starter
from clawdigger.access import DAYS as TOKEN_DAYS
from clawdigger.access import (
    MAX_BUDGET,
    MAX_DAYS,
    MAX_NAME,
    NONE,
    READ,
    WRITE,
    Creator,
    Rights,
    Token,
    Tokens,
    is_valid,
    spent_this_month,
)
from clawdigger.control import Control, Repositories
from clawdigger.limits import DAYS
from clawdigger.provider import BATCH_SHARE
from clawdigger.publish import confidential
from clawdigger.settings import (
    REPO_FILE,
    Settings,
    Unknown,
    approval_unclear,
    principle,
    principle_page,
)
from clawdigger.signin import SignIn, SignInError
from clawdigger.store import (
    WEB_PAGE,
    Job,
    Store,
    can_start_now,
    plain,
)

log = logging.getLogger("clawdigger")

COLOURS = 3  # models with a colour of their own in the diagram of the cost per repository
PORT = 8080
PAGE = 30  # jobs on one page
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
TOKENS = "/tokens"
_LEVELS = {NONE: "No access", READ: "Read", WRITE: "Read and write"}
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
    "Cost per repository, last {} days": "Kosten je Repository, letzte {} Tage", "Other models": "Andere Modelle",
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
    "The service does not know these entries in the settings of the repository and leaves them out. Either they are "
    "misspelt, or they need a newer version of the service.":
        "Der Dienst kennt diese Einträge in den Einstellungen des Repositorys nicht und lässt sie weg. Entweder sind sie "
        "falsch geschrieben, oder sie brauchen eine neuere Version des Dienstes.",
    "As long as there is an unknown entry under approve, only a person approves pull requests here.":
        "Solange unter approve ein unbekannter Eintrag steht, gibt hier nur ein Mensch Pull Requests frei.",
    "The service does not know these entries in clawdigger.yml and leaves them out. Either they are misspelt, or they "
    "need a newer version of the service. A restriction that is misspelt does not hold.":
        "Der Dienst kennt diese Einträge in clawdigger.yml nicht und lässt sie weg. Entweder sind sie falsch geschrieben, "
        "oder sie brauchen eine neuere Version des Dienstes. Eine falsch geschriebene Einschränkung gilt nicht.",
    "Line {}": "Zeile {}", "Unknown settings": "Unbekannte Einstellungen",
    "This repository has two settings files. Only {} counts, and {} has no effect.":
        "Dieses Repository hat zwei Dateien mit Einstellungen. Nur {} zählt, {} hat keine Wirkung.",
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
    "Start now": "Jetzt starten", "Continue": "Fortsetzen",
    "{} parts are finished already and cost nothing again.": "{} Teile sind schon fertig und kosten nicht noch einmal.",
    "The last review ended after {} of {} parts. Continue only reviews the other {}, in the same commit {}, and adds them "
    "to the result. Here, too, you first see what it will probably cost.":
        "Das letzte Review endete nach {} von {} Teilen. Fortsetzen prüft nur die übrigen {}, im selben Commit {}, und "
        "ergänzt das Ergebnis. Auch hier siehst du zuerst, was es voraussichtlich kostet.",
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
    "Access tokens": "Token", "New access token": "Neues Token", "Create": "Anlegen", "Revoke": "Sperren", "Ends": "Endet",
    "MCP server": "MCP-Server", "No access": "kein Zugriff", "Read": "nur lesen", "Read and write": "lesen und schreiben",
    "Change": "Ändern", "Save": "Speichern", "also confidential findings": "auch vertrauliche Befunde",
    "Created: {}. Ends: {}.": "Angelegt: {}. Endet: {}.", "Back to the access tokens": "Zurück zu den Token",
    "The token ends at once. This cannot be undone.": "Das Token endet sofort. Das lässt sich nicht rückgängig machen.",
    "With read and write, a token can pause repositories, estimate the review of a whole repository and stop it. Everything that "
    "costs money also needs a budget.":
        "Mit lesen und schreiben kann ein Token Repositories pausieren und das Review eines ganzen Repositorys schätzen lassen "
        "oder stoppen. Alles, was Geld kostet, braucht zusätzlich ein Budget.",
    "With a budget, a token can start reviews, end pauses and activate repositories. Only the reviews that it starts itself count "
    "for the budget. The limits of the server hold as well. 0: it cannot start any.":
        "Mit einem Budget kann ein Token Reviews starten, Pausen beenden und Repositories aktivieren. Nur Reviews, die es selbst "
        "startet, zählen gegen das Budget. Die Limits des Servers gelten auch. 0: Es kann keine starten.",
    "Budget": "Budget", "Budget per month in dollars": "Budget je Monat in Dollar",
    "{} of {} this month": "{} von {} in diesem Monat",
    "all": "alle", "no longer valid": "gilt nicht mehr", "All repositories, also later ones":
        "Alle Repositories, auch spätere", "May also read confidential findings":
        "Darf auch vertrauliche Befunde lesen", "Valid for how many days": "Gültig für wie viele Tage",
    "Programs use the API with them, and language models the MCP server. You only see your own ones.":
        "Programme nutzen damit die API, Sprachmodelle den MCP-Server. Du siehst hier nur deine eigenen.",
    "Without this, a token only learns that there are findings that could be security holes. A language model that reads them "
    "sends them to its provider.":
        "Ohne das erfährt ein Token nur, dass es Befunde gibt, die Sicherheitslücken sein könnten. Liest ein Sprachmodell "
        "sie, gehen sie an dessen Anbieter.",
    "There are only access tokens if the web page has a sign-in. See the installation guide.":
        "Token gibt es nur, wenn die Webseite eine Anmeldung hat. Siehe Installationsanleitung.",
    "Give a name, a number of days up to {}, access to the API or the MCP server, a budget up to {} dollars and at least one "
    "repository.":
        "Gib einen Namen, eine Zahl von Tagen bis {}, Zugriff auf die API oder den MCP-Server, ein Budget bis {} Dollar und "
        "mindestens ein Repository an.",
    "Copy": "Kopieren", "Copied": "Kopiert", "Please copy it by hand": "Bitte von Hand kopieren",
    "Copy the token now. Nobody can see it again later.": "Kopiere das Token jetzt. Später kann es niemand mehr sehen.",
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

        @relation(REV-092, scope=function)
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
            f'<a {_out(project.REPOSITORY + "/stargazers")} aria-label="{self._t("{} stars", self._stars)}">'
            f'★ {self._number(self._stars)}</a>')
        links = (f'<a {_out(project.REPOSITORY)} aria-label="{self._t("ClawDigger on GitHub")}">{_GITHUB_LOGO}GitHub</a>'
                 f'{stars}<a {_out(project.PAGES)}>Pages</a><a {_out(project.SPONSOR)}>♥ {self._t("Sponsor")}</a>')
        return f'<div class="project">{links}</div>'

    def _number(self, value: float, digits: int = 0) -> str:
        text = f"{value:,.{digits}f}"
        return text.translate(str.maketrans(",.", ".,")) if self.language == "de" else text

    def sign_in(self, ways: SignIn, error: SignInError | None = None) -> str:
        """@relation(REV-057, scope=function)"""
        title = self._t("Sign in")
        parts = ['<div class="card box"><img src="/logo.png" alt="" width="112" height="112"><h1>ClawDigger</h1>']
        if error:
            parts.append(f'<p class="alert" role="alert">{self._t(error.text, *error.values)}</p>')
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

    def __init__(self, settings: Settings, store: Store, language: str, now: float, creator: Creator | None = None,
                 stars: int | None = None, newest: str | None = None) -> None:
        super().__init__(language, creator.name if creator else "", stars)
        self._creator = creator
        self._newest = newest
        self._settings, self._store, self._now = settings, store, now
        self._control = Control(settings.control)
        self._repositories = Repositories(settings, self._control)
        self._tokens = Tokens(settings.tokens)

    def _tabs(self) -> dict[str, str]:
        return _TABS | ({TOKENS: "Access tokens"} if self._tokens.possible else {})

    def _version(self) -> str:
        """@relation(REV-091, scope=function)"""
        own = version("clawdigger")
        newer = project.is_newer(self._newest, own)
        shown = f'<span class="quiet">{self._t("Version {}", own)}{"" if newer is not False else " · " + self._t("up to date")}</span>'
        if newer:
            shown += (f'<a class="update" {_out(f"{project.REPOSITORY}/releases/tag/v{self._newest}")}>'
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
        """@relation(REV-040, REV-136, scope=function)"""
        parts = [f"<h1>{self._t('Overview')}</h1>"]
        if before is None:
            parts += [self._life(), self._unknown(self._settings.unknown, "The service does not know these entries in clawdigger.yml and leaves them out. Either they are misspelt, or they "
                                                  "need a newer version of the service. A restriction that is misspelt does not hold."),
                      self._paused(), f"<h2>{self._t('Limits')}</h2>", self._limits(),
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
        links = ", ".join(f'<a href="{address_of(name)}">{_e(name)}</a>' for name in names)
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

    def _warning(self, repository: str) -> str:
        """For the list of repositories. The page of the repository has the details."""
        setup = self._control.setup(repository) if repository in self._repositories.active() else None
        return f'<br><span class="bad">⚠ {self._t("Unknown settings")}</span>' if setup and setup.unknown else ""

    def repositories(self) -> str:
        """@relation(REV-048, REV-085, REV-136, scope=function)"""
        totals = self._store.totals(limits.first_day(self._now))
        rows = [[(f'{_e(name)}<br><a href="{address_of(name)}" aria-label="{self._t("Details")}: {_e(name)}">'
                 f'{self._t("Details")}</a>'), self._state(name) + self._warning(name) + self._activate(name), *(value for _, value in self._figures(totals.get(name)))]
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
        return f'<form class="switch" method="post" action="{address_of(name)}">{self._button("activate", "Activate")}</form>'

    def _figures(self, row: Mapping[str, Any] | None) -> list[tuple[str, str]]:
        """Name and value of what ``Store.totals`` knows about a repository."""
        reviews, pulls, recent, dollars = (row[key] if row else 0 for key in ("reviews", "pulls", "recent", "dollars"))
        return [("Reviews", self._number(reviews)), ("Pull requests", self._number(pulls)),
                (self._t("Cost, last {} days", DAYS), self._dollars(recent)), ("Cost in total", self._dollars(dollars))]

    def repository(self, name: str, before: int | None) -> str:
        """@relation(REV-048, REV-049, REV-086, scope=function)"""
        active = name in self._repositories.active()
        parts = [f'<h1>{_e(name)}</h1><p><a {_out(f"{self._settings.url}/{quote(name)}")}>GitHub</a></p>']
        if before is None:
            figures = self._figures(self._store.totals(limits.first_day(self._now)).get(name))
            parts += [self._switch(name) if active else self._inactive(name), self._facts(figures)]
            if active:
                parts += [f"<h2>{self._t('Settings of the repository')}</h2>", self._setup(name),
                          f"<h2>{self._t('Whole repository')}</h2>", self._whole(name)]
            parts += [f"<h2>{self._t('Commands')}</h2>", self._commands(name)]
        parts += [f"<h2>{self._t('Reviews')}</h2>", self._reviews(before, address_of(name), name)]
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
                f'action="{address_of(name)}">{self._button("activate", "Activate")}'
                f'{self._button("quiet", "Activate, but write nothing on GitHub")}</form>')

    def _setup(self, name: str) -> str:
        """@relation(REV-087, REV-136, scope=function)"""
        setup = self._control.setup(name)
        if setup is None:
            return f'<p class="quiet">{self._t("The service looks for {} in a moment.", REPO_FILE)}</p>'
        if setup.exists:
            file = setup.file or REPO_FILE
            address = f"{self._settings.url}/{quote(name)}/blob/HEAD/{file}"
            text = self._t("This repository has two settings files. Only {} counts, and {} has no effect.", file, setup.overruled)
            return (f'<p><a {_out(address)}>{self._t("{} exists.", file)}</a></p>'
                    + (f'<p class="bad">⚠ {text}</p>' if setup.overruled else "") + self._unknown(setup.unknown, "The service does not know these entries in the settings of the repository and leaves them out. Either they are "
                                    "misspelt, or they need a newer version of the service."))
        if setup.pull.startswith("https://"):
            return (f'<p>{self._t("The service has opened a pull request that adds {}:", REPO_FILE)} '
                    f'<a {_out(setup.pull)}>{_e(setup.pull)}</a></p>')
        refused = (f'<p class="quiet">{self._t("The service could not open a pull request for it: {}", setup.refused)}</p>'
                   if setup.refused else "")
        branch = (self._control.found().branches or {}).get(name, "HEAD")
        return (f'<p>{self._t("There is no {}, so the defaults hold.", REPO_FILE)}</p>{refused}'
                f'<p><a class="button" {_out(starter.link(self._settings.url, name, branch))}>'
                f'{self._t("Create the file on GitHub")}</a></p><details><summary>{self._t("Content to copy")}</summary>'
                f'<div class="wide"><pre>{_e(starter.TEXT)}</pre></div></details>')

    def _unknown(self, entries: Sequence[Unknown], text: str) -> str:
        if not entries:
            return ""
        items = "".join(f"<li>{self._t('Line {}', entry.line)}: <code>{_e(entry.name)}</code></li>" for entry in entries)
        more = (f"<p>{self._t("As long as there is an unknown entry under approve, only a person approves pull requests here.")}</p>"
                if approval_unclear(entries) else "")
        return f'<p class="bad">⚠ {self._t(text)}</p><ul>{items}</ul>{more}'

    def _button(self, value: str, text: str) -> str:
        return f'<button name="action" value="{value}">{self._t(text)}</button>'

    def _whole(self, name: str) -> str:
        """@relation(REV-052, REV-120, scope=function)"""
        if not self._control.possible:
            return f'<p class="quiet">{self._t("None.")}</p>'
        if order := self._control.order(name):
            return "<p>" + self._t("The service counts the files. The estimate appears here in a moment."
                                   if order in ("standard", "deep", "continue") else "The service has not taken the order yet.") + "</p>"
        form = f'<form class="switch" method="post" action="{address_of(name)}">{{}}</form>'
        job = self._store.open_whole(name)
        if job is None:
            text = self._t("Reviews all files as they are now. First you see what it will probably cost, and it only "
                           "starts when you confirm that.") + " " + self._t(
                "The result also becomes an issue on GitHub. What could be a security hole is not in it, but in a private "
                "draft of a security advisory, or only here if GitHub does not allow one."
                if self._repositories.publishes(name) else
                "The result only stands here, because the service writes nothing on GitHub for this repository.")
            return (f'<p class="quiet">{text}</p>'
                    + form.format(self._button("standard", "Standard") + self._button("deep", "Deep"))
                    + self._rest(name, form) + self._last(name))
        count = self._store.parts(job)
        if job.state == "offered":
            facts = self._t("{} lines in {} parts, commit {}, {}", self._number(count["lines"] or 0), count["total"],
                            job.head[:12], "Deep" if job.deep else "Standard")
            if finished := self._store.parts_of_all(job)[0]:
                facts += ". " + self._t("{} parts are finished already and cost nothing again.", finished)
            text = self._t("It uses the same limits as the reviews of pull requests. If they are used up, it waits "
                           "between two parts and goes on by itself. Reviews of pull requests come first, but then also "
                           "have to wait for the limits.")
            half = self._t("or {} with the Batch API", self._dollars(job.estimate * BATCH_SHARE))
            return (f'<p><span class="number">{self._t("About {}", self._dollars(job.estimate))}</span> {half}</p>'
                    f'<p>{facts}</p><form method="post" action="{address_of(name)}">{self._start_whole(job)}</form>'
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

    def _rest(self, name: str, form: str) -> str:
        """@relation(REV-103, scope=function)"""
        job = self._store.unfinished_whole(name)
        if job is None:
            return ""
        done, total = self._store.parts_of_all(job)
        text = self._t("The last review ended after {} of {} parts. Continue only reviews the other {}, in the same commit {}, "
                       "and adds them to the result. Here, too, you first see what it will probably cost.",
                       done, total, total - done, job.head[:12])
        return f'<p class="quiet">{text}</p>{form.format(self._button("continue", "Continue"))}'

    def _last(self, name: str) -> str:
        job: Job | None = self._store.latest_job(name, 0)
        if job is None:
            return ""
        reason = f": {_e(plain(job.reason))}" if job.reason else ""
        return (f'<p>{self._t("Last time:")} <a href="/jobs/{job.id}">{self._time(job.created)}</a>, '
                f'{self._t(job.state)}{reason}</p>')

    def _switch(self, name: str) -> str:
        """@relation(REV-049, REV-086, scope=function)"""
        if not self._control.possible:
            text = self._t("Pausing is not possible, because the web page cannot write to the volume control. See the installation guide.")
            return f'<p>{self._state(name)}</p><p class="quiet">{text}</p>'
        paused = self._control.paused_since(name) is not None
        text = self._t("Nothing new is reviewed here. New pull requests and commands get a comment that says so. When "
                       "the pause ends, the reviews that were left out in open pull requests start by themselves.")
        return (f'<form class="switch" method="post" action="{address_of(name)}"><span>{self._state(name)}</span>'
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
        """@relation(REV-040, scope=function)"""
        job = self._store.job(number)
        if job is None:
            return None
        where = f"{self._settings.url}/{quote(job.repository)}"
        if job.number:
            name = f"{_e(job.repository)}#{job.number}"
            parts = [f'<h1>{_e(job.title)}</h1><p><a {_out(f"{where}/pull/{job.number}")}>{name}</a></p>']
        else:
            name = self._t("{}, whole repository", job.repository)
            parts = [f'<h1>{name}</h1><p><a href="{address_of(job.repository)}">{_e(job.repository)}</a></p>']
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
            rows = [[f"{self._principle(item['finding'])}{_e(item['finding']['title'])}<br>{self._place(item['finding'], blob)}", _text(item["reason"])]
                    for item in data["fixed"]]
            parts.append(f"<h2>{self._t('Fixed since the last review')}</h2>" + self._table(("Finding", "Reason"), rows))
        if data.get("requirements"):
            tree = _e("\n".join(data["requirements"]))
            parts.append(f'<h2>{self._t("Requirements")}</h2><div class="wide"><pre>{tree}</pre></div>')
        if data["dropped"]:
            rows = [[f"{self._principle(item['finding'])}{_e(item['finding']['title'])}<br>{self._place(item['finding'], blob)}", _text(item["reason"])]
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
            links.append(f'<a {_out(f"{where}/issues/{stands["issue"]}")}>{self._t("Issue {}", stands["issue"])}</a>')
        for one in (*self._store.continued(job), job):
            if (draft := self._store.whole_result(one)["advisory"]).startswith("https://"):
                links.append(f'<a {_out(draft)}>{self._t("Draft of a security advisory")}</a>')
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
        return (f'<a {_out(f"{blob}/{quote(path)}#L{int(found["line"])}")}>'
                f'{_e(found["path"])}:{int(found["line"])}</a>')

    def _principle(self, found: dict[str, Any]) -> str:
        """Start of the title of a clean code remark, with a link to the explanation."""
        name = principle(found["kind"], found["rule"])
        return f'<a {_out(principle_page(name, self.language == "de"))}>{name}</a>: ' if name else ""

    def _finding(self, found: dict[str, Any], blob: str, secret: bool = False) -> str:
        level = f"{self._t(found['severity'])}: " if found["kind"] == "defect" else self._principle(found)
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

    # Access tokens ---------------------------------------------------------

    def tokens(self, error: bool = False) -> str | None:
        """The own ones of the person. Without the volume, the installation has no API. With an error the page does not
        update itself, because the message would vanish then.

        @relation(REV-095, REV-098, scope=function)
        """
        if not self._tokens.possible:
            return None
        title = self._t("Access tokens")
        text = self._t("Programs use the API with them, and language models the MCP server. You only see your own ones.")
        head = f'<h1>{title}</h1><p class="quiet">{text}</p>'
        if self._creator is None:
            text = self._t("There are only access tokens if the web page has a sign-in. See the installation guide.")
            return self.html(title, f"{head}<p>{text}</p>", tab=TOKENS)
        rows = [self._token(token) for token in self._tokens.of(self._creator)]
        table = (self._table(("Name", "API", "MCP server", "Budget", "Repositories", "Ends", ""), rows) if rows
                 else f'<p class="quiet">{self._t("None.")}</p>')
        form = self._token_form(TOKENS, "", Rights(READ, READ, False, None), "create", "Create")
        return self.html(title, f'{head}{self._alert(error)}{table}<h2>{self._t("New access token")}</h2>{form}', tab=TOKENS,
                         live=not error)

    def token(self, number: str, error: bool = False) -> str | None:
        """What one token may do, to change it. @relation(REV-098, scope=function)"""
        token = self._tokens.get(number, self._creator) if self._creator else None
        if token is None:
            return None
        title, address = _e(token.name), f"{TOKENS}/{token.id}"
        form = self._token_form(address, token.name, token.rights, "change", "Save",
                                repositories_for(token, self._repositories))
        facts = self._t("Created: {}. Ends: {}.", self._time(token.created), self._time(token.until))
        return self.html(title, f'<h1>{title}</h1><p class="quiet">{facts}</p>{self._alert(error)}{form}'
                                f'<h2>{self._t("Revoke")}</h2><form class="switch" method="post" action="{address}">'
                                f'{self._button("revoke", "Revoke")}<span class="quiet">'
                                f'{self._t("The token ends at once. This cannot be undone.")}</span></form>'
                                f'<p><a href="{TOKENS}">{self._t("Back to the access tokens")}</a></p>', tab=TOKENS, live=not error)

    def _alert(self, error: bool) -> str:
        if not error:
            return ""
        text = self._t("Give a name, a number of days up to {}, access to the API or the MCP server, a budget up to {} dollars "
                       "and at least one repository.", MAX_DAYS, MAX_BUDGET)
        return f'<p class="alert" role="alert">{text}</p>'

    def _token(self, token: Token) -> list[str]:
        rights, ends = token.rights, _words(self._time(token.until))
        if not is_valid(token, self._settings, self._control, self._now):
            ends += f'<br><span class="bad">{self._t("no longer valid")}</span>'
        seen = self._t("all") if rights.repositories is None else "<br>".join(map(_e, rights.repositories))
        if rights.security:
            seen += f'<br><span class="quiet">{self._t("also confidential findings")}</span>'
        change = f'{self._t("Change")}: {_e(token.name)}'
        # The name leads there, too, because on a phone the button only comes after scrolling.
        return [f'<a href="{TOKENS}/{token.id}">{_e(token.name)}</a>', _words(self._t(_LEVELS[rights.api])),
                _words(self._t(_LEVELS[rights.mcp])), _words(self._budget(token)), seen, ends,
                f'<a class="button" href="{TOKENS}/{token.id}" aria-label="{change}">{self._t("Change")}</a>']

    def _budget(self, token: Token) -> str:
        """Also what a token has cost whose budget somebody has taken away. @relation(REV-100, scope=function)"""
        used = spent_this_month(token, self._settings, self._store, self._now)
        if not token.rights.budget and not used:
            return self._t("none")
        return self._t("{} of {} this month", *(self._dollars(value).replace(" ", "\N{NO-BREAK SPACE}")
                                                 for value in (used, token.rights.budget)))

    def _token_form(self, address: str, name: str, rights: Rights, action: str, label: str,
                    repositories: Collection[str] | None = None) -> str:
        """``repositories``: those to choose from, otherwise the active ones."""
        def box(field: str, value: str, text: str, on: bool) -> str:
            return (f'<label class="choice"><input type="checkbox" name="{field}" value="{_e(value)}"{" checked" if on else ""}>'
                    f'{text}</label>')

        def level(field: str, title: str, chosen: str) -> str:
            options = "".join(f'<option value="{value}"{" selected" if value == chosen else ""}>{self._t(text)}</option>'
                              for value, text in _LEVELS.items())
            return f'<label class="field">{self._t(title)}<select name="{field}">{options}</select></label>'

        names = "".join(box("repository", one, _e(one), rights.repositories is not None and one in rights.repositories)
                        for one in (self._repositories.active() if repositories is None else repositories))
        days = "" if action == "change" else (
            f'<label class="field">{self._t("Valid for how many days")}<input name="days" type="number" min="1" '
            f'max="{MAX_DAYS}" value="{TOKEN_DAYS}" required></label>')
        write = self._t("With read and write, a token can pause repositories, estimate the review of a whole repository and "
                        "stop it. Everything that costs money also needs a budget.")
        spend = self._t("With a budget, a token can start reviews, end pauses and activate repositories. Only the reviews that "
                        "it starts itself count for the budget. The limits of the server hold as well. 0: it cannot start any.")
        secret = self._t("Without this, a token only learns that there are findings that could be security holes. A language "
                         "model that reads them sends them to its provider.")
        return (f'<form class="token" method="post" action="{address}">'
                f'<label class="field">{self._t("Name")}<input name="name" value="{_e(name)}" maxlength="{MAX_NAME}" '
                f'autocomplete="off" required></label>{days}'
                f'<div class="levels">{level("api", "API", rights.api)}{level("mcp", "MCP server", rights.mcp)}</div>'
                f'<p class="quiet">{write}</p><label class="field">{self._t("Budget per month in dollars")}<input name="budget" '
                f'type="number" min="0" max="{MAX_BUDGET}" step="0.01" value="{rights.budget:g}" required></label>'
                f'<p class="quiet">{spend}</p><fieldset><legend>{self._t("Repositories")}</legend>'
                f'{box("all", "on", self._t("All repositories, also later ones"), rights.repositories is None)}'
                f'<div class="only-some">{names}</div></fieldset>'
                f'{box("security", "on", self._t("May also read confidential findings"), rights.security)}'
                f'<p class="quiet">{secret}</p>{self._button(action, label)}</form>')

    def created_token(self, token: Token, secret: str) -> str:
        """The only page that ever shows the token. It does not update itself, because the token would vanish then.

        @relation(REV-102, scope=function)
        """
        title = self._t("New access token")
        rights = token.rights
        facts = "".join(f"<dt>{self._t(name)}</dt><dd>{value}</dd>" for name, value in (
            ("API", self._t(_LEVELS[rights.api])), ("MCP server", self._t(_LEVELS[rights.mcp])),
            ("Budget", self._budget(token)), ("Ends", self._time(token.until))))
        return self.html(title, (
            f'<h1>{title}</h1><section class="card new-token"><h2>{_e(token.name)}</h2>'
            f'<p id="once">{self._t("Copy the token now. Nobody can see it again later.")}</p>'
            f'<div class="copying"><code class="secret" aria-describedby="once">{_e(secret)}</code>'
            f'<button type="button" class="copy" aria-live="polite" data-done="✓ {self._t("Copied")}" '
            f'data-failed="{self._t("Please copy it by hand")}" hidden>{self._t("Copy")}</button></div>'
            f'<dl>{facts}</dl></section><p><a class="button" href="{TOKENS}">{self._t("Back to the access tokens")}</a></p>'
            '<script src="/copy.js" defer></script>'), tab=TOKENS, live=False)

    # Consumption ---------------------------------------------------------

    def consumption(self) -> str:
        """@relation(REV-040, scope=function)"""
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
            f"<h2>{self._t('Cost per repository, last {} days', DAYS)}</h2>", self._shares(groups),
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

    def _shares(self, groups: dict[tuple[str, str], list[float]]) -> str:
        """One bar per repository, divided by model. The table below has the same numbers."""
        models: dict[str, float] = {}
        for (_, model), (*_, dollars) in groups.items():
            models[model] = models.get(model, 0.0) + dollars
        # More colours would be hard to tell apart. In the order of their names, the colours stay when the same
        # models change places by cost. They can only change when a model joins or leaves the named ones.
        paid = sorted((model for model in models if models[model] > 0), key=lambda model: -models[model])
        named = sorted(paid[:COLOURS], reverse=True)
        names = [*named, self._t("Other models")] if len(paid) > COLOURS else named
        bars: dict[str, list[float]] = {}
        for (repository, model), (*_, dollars) in groups.items():
            if dollars > 0:
                bar = bars.setdefault(repository, [0.0] * len(names))
                bar[named.index(model) if model in named else COLOURS] += dollars
        if not bars:
            return ""
        width, left, right, row, thick = 960, 264, 88, 32, 16
        scale = (width - left - right) / max(map(sum, bars.values()))
        parts = []
        for number, (repository, bar) in enumerate(sorted(bars.items(), key=lambda b: -sum(b[1]))):
            top, x, last = 8 + number * row, float(left), max(place for place, dollars in enumerate(bar) if dollars)
            middle, y, marks = top + row / 2 + 4, top + (row - thick) // 2, ""
            for place, dollars in enumerate(bar):
                if not dollars:
                    continue
                # A gap of two separates the parts. Even the smallest part stays visible.
                gap = 0 if place == last else 2
                wide = max(dollars * scale - gap, 1.0)
                round_ = min(4.0, wide) if place == last else 0.0
                marks += (f'<path class="part model-{place}" d="M{x:.1f} {y}h{wide - round_:.1f}q{round_:.1f} 0 {round_:.1f} '
                          f'{round_:.1f}v{thick - 2 * round_:.1f}q0 {round_:.1f} {-round_:.1f} {round_:.1f}H{x:.1f}z"/>')
                x += wide + gap
            short = repository if len(repository) <= 36 else f"{repository[:17]}…{repository[-18:]}"  # Names often differ at the end.
            told = [f"{repository}: {self._dollars(sum(bar))}",
                    *(f"{name}: {self._dollars(dollars)}" for name, dollars in zip(names, bar, strict=True) if dollars)]
            parts.append(f'<g><rect class="hit" x="0" y="{top}" width="{width}" height="{row}"/>'
                         f'<text x="{left - 12}" y="{middle:.0f}" text-anchor="end">{_e(short)}</text>{marks}'
                         f'<text class="sum" x="{x + 8:.1f}" y="{middle:.0f}">{self._dollars(sum(bar))}</text>'
                         f"<title>{_e(chr(10).join(told))}</title></g>")
        height = 16 + len(bars) * row
        parts.append(f'<line class="grid" x1="{left - .5}" x2="{left - .5}" y1="8" y2="{height - 8}"/>')
        legend = "".join(f'<span><i class="key model-{place}"></i>{_e(name)}</span>' for place, name in enumerate(names))
        return (f'<div class="wide shares">{f"""<p class="legend">{legend}</p>""" if len(names) > 1 else ""}'
                f'<svg class="chart" viewBox="0 0 {width} {height}" role="img" '
                f'aria-label="{self._t("Cost per repository, last {} days", DAYS)}">{"".join(parts)}</svg></div>')


def _words(text: str) -> str:
    """Breaks a narrow cell of a table only between words. ``text`` is escaped already."""
    return " ".join(f'<span class="line">{word}</span>' for word in text.split(" "))


def repositories_for(token: Token, repositories: Repositories) -> tuple[str, ...]:
    """Those to choose from when somebody changes a token. It may keep one that is no longer active."""
    return tuple(dict.fromkeys((*repositories.active(), *(token.rights.repositories or ()))))


def address_of(repository: str) -> str:
    """The page of a repository. The settings only allow names without special characters."""
    return f"/repositories/{quote(repository)}"


def _next(clock_time: str, now: float) -> float:
    """When it is this time next, in the time zone of the page."""
    hour, minute = map(int, clock_time.split(":"))
    today = datetime.fromtimestamp(now).replace(hour=hour, minute=minute, second=0, microsecond=0)
    at = today.timestamp()
    return at if at > now else (today + timedelta(days=1)).timestamp()


def order_of(body: bytes, now: float) -> str:
    """What a form of a repository asks for, as the service reads it, or nothing if it is not one of these forms.

    @relation(REV-052, REV-073, REV-074, REV-075, scope=function)
    """
    pairs = parse_qsl(body.decode("ascii", "replace"), keep_blank_values=True)
    fields = dict(pairs)
    action = fields.pop("action", "")
    if action in ("pause", "end", "standard", "deep", "continue", "activate", "quiet", "deactivate") and len(pairs) == 1:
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


def _out(address: str) -> str:
    """Attributes of a link that leaves the web page, for example to GitHub. @relation(REV-104, scope=function)"""
    return f'href="{_e(address)}" target="_blank" rel="noopener"'


def _text(text: str) -> str:
    """Text of the model. Only `code` gets a form of its own."""
    return re.sub(r"`([^`\n]+)`", r"<code>\1</code>", _e(text))


def is_german(header: str) -> bool:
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
    """Another name would let a web page of a stranger read this one (DNS rebinding).

    @relation(REV-050, scope=function)
    """
    host = urlsplit(f"//{header}").hostname or ""
    if host == "localhost" or host in names:
        return True
    try:
        ipaddress.ip_address(host)
    except ValueError:
        return False
    return True
