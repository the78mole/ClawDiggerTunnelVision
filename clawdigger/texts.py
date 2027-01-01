"""The fixed texts of reviews, checks and answers, and their translation.

English and German are part of the program. For every other language, a small model translates
the texts once. Only texts of this file go to the model, nothing from a repository.

@relation(REV-047, scope=file)
"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping
from typing import Any

from clawdigger.provider import Provider

_GERMAN = {
    "Reviewer's guide": "Reviewer's Guide", "No blocking finding": "Kein blockierender Befund",
    "Blocking findings: {}": "Blockierende Befunde: {}", "Findings": "Befunde", "none": "keine",
    "Clean code remarks": "Hinweise zu Clean Code",
    "This is only a hint, not an approval.": "Das ist nur ein Hinweis, keine Freigabe.",
    "No finding is open, all conversations are closed, and the checks are green. Fixed rules decide about this "
    "approval, but they rely on a review by a language model, which can be wrong.":
        "Kein Befund ist offen, alle Unterhaltungen sind geschlossen, und die Checks sind grün. Über diese Freigabe "
        "entscheiden feste Regeln, sie stützen sich aber auf das Review eines Sprachmodells, das sich irren kann.",
    "ClawDigger does not approve this any more.": "ClawDigger gibt das nicht mehr frei.",
    "The approval was taken back.": "Die Freigabe wurde zurückgenommen.",
    "There was a new push.": "Es gab einen neuen Push.",
    "The pull request comes from a fork.": "Der Pull Request kommt aus einem Fork.",
    "The pull request is a draft.": "Der Pull Request ist ein Entwurf.",
    "Nobody can approve a pull request of their own.": "Niemand kann einen eigenen Pull Request freigeben.",
    "There is no finished review of this commit.": "Zu diesem Commit gibt es kein fertiges Review.",
    "There are open findings.": "Es gibt offene Befunde.",
    "There are open conversations.": "Es gibt offene Unterhaltungen.",
    "The target branch is not the one of the review.": "Der Ziel-Branch ist nicht der des Reviews.",
    "The change contains files that only a person may approve.":
        "Die Änderung enthält Dateien, die nur ein Mensch freigeben darf.",
    "The change contains files that the review does not read.":
        "Die Änderung enthält Dateien, die das Review nicht liest.",
    "The checks are not green.": "Die Checks sind nicht grün.", "There are no checks.": "Es gibt keine Checks.",
    "In this order": "In dieser Reihenfolge", "Static analysers": "Statische Prüfer", "Requirements": "Anforderungen",
    "Analyser": "Prüfer", "Files": "Dateien", "State": "Zustand", "Messages": "Meldungen", "Confirmed": "Bestätigt",
    "ran": "gelaufen", "not installed": "nicht installiert",
    "The description covers only the first part of this large change.":
        "Die Beschreibung umfasst nur den ersten Teil dieser großen Änderung.",
    "There is no description, because the model gave no answer.":
        "Die Beschreibung fehlt, weil das Modell nicht geantwortet hat.",
    "critical": "kritisch", "high": "hoch", "medium": "mittel", "low": "niedrig",
    "Clean code": "Clean Code", "First reported by {}.": "Zuerst gemeldet von {}.",
    "Found by a fixed check, without the model.": "Von einer festen Prüfung gefunden, ohne das Modell.",
    "Commit {}, {} reviewed lines, {} $, {} input tokens ({} from the cache), {} output tokens, model {}.":
        "Commit {}, {} geprüfte Zeilen, {} $, {} Tokens Eingabe ({} aus dem Cache), {} Tokens Ausgabe, Modell {}.",
    "Written by [ClawDigger]({}) with a language model, which can be wrong.":
        "Geschrieben von [ClawDigger]({}) mit einem Sprachmodell, das sich irren kann.",
    "The service does not know these entries in the settings of the repository and leaves them out. Either they are "
    "misspelt, or they need a newer version of the service.":
        "Der Dienst kennt diese Einträge in den Einstellungen des Repositorys nicht und lässt sie weg. Entweder sind sie "
        "falsch geschrieben, oder sie brauchen eine neuere Version des Dienstes.",
    "As long as there is an unknown entry under approve, only a person approves pull requests here.":
        "Solange unter approve ein unbekannter Eintrag steht, gibt hier nur ein Mensch Pull Requests frei.",
    "This repository has two settings files. Only {} counts, and {} has no effect.":
        "Dieses Repository hat zwei Dateien mit Einstellungen. Nur {} zählt, {} hat keine Wirkung.",
    "Only the part since commit {} was reviewed.": "Geprüft wurde nur der Teil seit Commit {}.",
    "Fixed with commit {}": "Behoben mit Commit {}", "Changes recommended": "Änderungen empfohlen",
    "Only small remarks": "Nur kleine Hinweise", "No open findings": "Keine offenen Befunde",
    "Open findings: {}": "Offene Befunde: {}", "Done: {}": "Erledigt: {}", "{} open": "{} offen", "{} new": "{} neu",
    "{} done": "{} erledigt", "new": "neu", "still open": "weiter offen", "closed by {}": "geschlossen von {}",
    "closed by hand": "von Hand geschlossen", "line {}": "Zeile {}",
    "Without a comment of its own": "Ohne eigenen Kommentar",
    "not in the part of the change that GitHub shows": "nicht in dem Teil der Änderung, den GitHub anzeigt",
    "The list of findings is in the newest review.": "Die Liste der Befunde steht im neuesten Review.",
    "The review of commit {} is ordered (job {}).": "Das Review zu Commit {} ist beauftragt (Auftrag {}).",
    "The guide is written again.": "Der Guide wird neu geschrieben.",
    "There is no review yet. Start one with `{}`.": "Es gibt noch kein Review. Starte eines mit `{}`.",
    "Closed conversations: {}.": "Geschlossene Unterhaltungen: {}.",
    "The conversations stay open: {}.": "Die Unterhaltungen bleiben offen: {}.",
    "the GitHub App needs the permission \"Contents: Read and write\" for this":
        "Die GitHub App braucht dafür das Recht „Contents: Read and write“",
    "GitHub refused: {}": "GitHub hat abgelehnt: {}",
    "ClawDigger does not write here any more.": "ClawDigger schreibt hier nicht mehr.",
    "You may not start a deep review here.": "Ein tiefes Review darfst du hier nicht starten.",
    "Commands, each at the beginning of a line:": "Befehle, jeweils am Anfang einer Zeile:",
    "review what is new": "Neues prüfen", "the whole change again with the better model": "die ganze Änderung noch einmal mit dem besseren Modell",
    "also beyond the limits": "auch über die Limits hinaus", "write the guide again": "den Guide neu schreiben",
    "close all conversations of this bot": "alle Unterhaltungen dieses Bots schließen",
    "No review: {}.": "Kein Review: {}.", "The review waits about {} h: {}.": "Das Review wartet rund {} h: {}.",
    "`{}` starts it all the same.": "`{}` startet es trotzdem.",
    "ClawDigger is paused for this repository. When the pause ends, it looks at this pull request by itself.":
        "ClawDigger ist für dieses Repository pausiert. Endet die Pause, sieht es sich diesen Pull Request von selbst an.",
    "ClawDigger is paused for this repository and has not carried out the command. Write it again when the pause ends.":
        "ClawDigger ist für dieses Repository pausiert und hat den Befehl nicht ausgeführt. "
        "Schreib ihn nach dem Ende der Pause noch einmal.",
    "The review has been waiting for {}": "Das Review wartet seit {}",
    "The review starts in about {}": "Das Review startet in etwa {}", "Next attempt in about {}": "Nächster Versuch in etwa {}",
    "The review waits until the merge conflict is resolved": "Das Review wartet, bis der Merge-Konflikt gelöst ist",
    "Then it starts by itself.": "Dann startet es von selbst.",
    "It starts by itself.": "Es startet von selbst.", "`{}` starts it at once.": "`{}` startet es sofort.",
    "An attempt failed. The next one starts by itself.": "Ein Versuch ist fehlgeschlagen. Der nächste startet von selbst.",
    "Step {} of {}: {}": "Schritt {} von {}: {}",
    "Search for errors": "Fehlersuche", "Search line by line": "Suche Zeile für Zeile",
    "Search for errors in sequences": "Suche nach Fehlern in Abläufen",
    "Counter-check": "Gegenprüfung", "Write the guide and the result": "Guide und Ergebnis schreiben",
    "Candidates: {}, dropped: {}": "Kandidaten: {}, verworfen: {}", "dropped": "verworfen",
    "Candidates so far, before the counter-check: {}": "Kandidaten bisher, vor der Gegenprüfung: {}",
    "The review is running": "Das Review läuft", "The result comes into the pull request.": "Das Ergebnis kommt in den Pull Request.",
    "The review is finished and is being written": "Das Review ist fertig und wird geschrieben", "No review": "Kein Review",
    "Replaced by a newer review": "Durch ein neueres Review ersetzt",
    "The review failed": "Das Review ist fehlgeschlagen",
    "The review could not be written": "Das Review ließ sich nicht schreiben",
    "The log of the service has the reason.": "Den Grund nennt das Log des Dienstes.",
    "The rest is cut off.": "Der Rest ist abgeschnitten.", "{} more lines": "{} weitere Zeilen",
    # Whole repositories
    "review of the whole repository, commit {}": "Review des ganzen Repositorys, Commit {}",
    "There are also findings that could be security holes. They stand in private drafts of security advisories: {}.":
        "Es gibt außerdem Befunde, die Sicherheitslücken sein könnten. Sie stehen in privaten Entwürfen von Security "
        "Advisories: {}.",
    "There are also findings that could be security holes. They stand in a [private draft of a security advisory]({}).":
        "Es gibt außerdem Befunde, die Sicherheitslücken sein könnten. Sie stehen in einem "
        "[privaten Entwurf einer Security Advisory]({}).",
    "There are also findings that could be security holes. They only stand on the web page of ClawDigger.":
        "Es gibt außerdem Befunde, die Sicherheitslücken sein könnten. Sie stehen nur auf der Webseite von ClawDigger.",
    "Only {} of {} parts were reviewed.": "Geprüft wurden nur {} von {} Teilen.",
    "Not reviewed, too large": "Nicht geprüft, zu groß", "{} more": "{} weitere",
    "A language model has found this. Check each finding before you publish anything.":
        "Das hat ein Sprachmodell gefunden. Prüfe jeden Befund, bevor du etwas veröffentlichst.",
    # Known vulnerabilities in packages
    "Comparison with the list of known vulnerabilities, {}: {}": "Vergleich mit der Liste bekannter Sicherheitslücken, {}: {}",
    "Only generated files or data are new. So only the packages were compared, without the model.":
        "Neu sind nur generierte Dateien oder Daten. Deshalb wurden nur die Pakete verglichen, ohne das Modell.",
    "`{0}` {1} has a known vulnerability: {2}, {3}": "`{0}` {1} hat eine bekannte Sicherheitslücke: {2}, {3}",
    "`{0}` {1} can break memory safety without unsafe code: {2}, {3}":
        "`{0}` {1} kann die Speichersicherheit auch ohne unsafe-Code verletzen: {2}, {3}",
    "Fixed in version {0}.": "Behoben in Version {0}.",
    "There is no fixed version yet.": "Es gibt noch keine Version, in der das behoben ist.",
    "It only affects these systems: {0}.": "Es betrifft nur diese Systeme: {0}.",
    "Other names: {0}.": "Andere Namen: {0}.",
    # Criteria of the OpenSSF
    "Criteria of the OpenSSF": "Kriterien der OpenSSF", "Criterion": "Kriterium", "Note": "Hinweis",
    "Only the files of the repository were compared. This is not the score of the OpenSSF Scorecard.":
        "Verglichen wurden nur die Dateien des Repositorys. Das ist nicht der Score des OpenSSF Scorecard.",
    "met": "erfüllt", "missing": "fehlt", "cannot be seen in the files": "aus den Dateien nicht erkennbar",
    "Security policy": "Sicherheitsrichtlinie", "License": "Lizenz", "Guide for contributors": "Anleitung für Beiträge",
    "Automatic updates of dependencies": "Automatische Updates von Abhängigkeiten",
    "Security analysis of the code (SAST)": "Sicherheitsanalyse des Codes (SAST)", "Fuzzing": "Fuzzing",
    "Signed releases": "Signierte Releases",
    "No compiled programs in the repository": "Keine kompilierten Programme im Repository",
    "Protection of the main branch": "Schutz des Haupt-Branches",
    "A file SECURITY.md says how to report a vulnerability in private. GitHub also takes one from the repository .github of the account.":
        "Eine Datei SECURITY.md sagt, wie man eine Sicherheitslücke vertraulich meldet. GitHub nimmt auch eine aus dem "
        "Repository .github des Kontos.",
    "A file LICENSE belongs in the top folder.": "Eine Datei LICENSE gehört in den obersten Ordner.",
    "A file CONTRIBUTING.md explains how to contribute.": "Eine Datei CONTRIBUTING.md erklärt, wie man beiträgt.",
    "There are no settings of Dependabot or Renovate.": "Es gibt keine Einstellungen von Dependabot oder Renovate.",
    "No workflow runs a known tool. CodeQL can also be switched on in the settings on GitHub.":
        "Kein Workflow startet ein bekanntes Werkzeug. CodeQL lässt sich auch in den Einstellungen auf GitHub einschalten.",
    "There is no known fuzzing tool in the code. OSS-Fuzz keeps its settings elsewhere.":
        "Im Code steht kein bekanntes Fuzzing-Werkzeug. OSS-Fuzz hat seine Einstellungen an anderer Stelle.",
    "The workflows publish releases, but do not sign them.": "Die Workflows veröffentlichen Releases, signieren sie aber nicht.",
    "No workflow publishes releases.": "Kein Workflow veröffentlicht Releases.",
    "Nobody can review compiled programs.": "Kompilierte Programme kann niemand prüfen.",
    "This stands in the settings on GitHub, under Rules.": "Das steht in den Einstellungen auf GitHub, unter Rules.",
    "The security policy is gone. Nobody can see any more how to report a vulnerability in private.":
        "Die Sicherheitsrichtlinie ist weg. Niemand sieht mehr, wie man eine Sicherheitslücke vertraulich meldet.",
    "The license is gone. Without one, nobody may use the code.": "Die Lizenz ist weg. Ohne sie darf niemand den Code nutzen.",
    "The guide for contributors is gone.": "Die Anleitung für Beiträge ist weg.",
    "The settings of Dependabot or Renovate are gone. Updates of dependencies no longer come by themselves.":
        "Die Einstellungen von Dependabot oder Renovate sind weg. Updates von Abhängigkeiten kommen nicht mehr von selbst.",
    "The fuzzing is gone.": "Das Fuzzing ist weg.",
    "The security analysis of the code (SAST) no longer runs in the workflows.":
        "Die Sicherheitsanalyse des Codes (SAST) läuft nicht mehr in den Workflows.",
    "The workflows still publish releases, but no longer sign them.":
        "Die Workflows veröffentlichen weiter Releases, signieren sie aber nicht mehr.",
    "This file is a compiled program. Nobody can review it or see whether it belongs to the source code.":
        "Diese Datei ist ein kompiliertes Programm. Niemand kann sie prüfen oder sehen, ob sie zum Quellcode gehört.",
    # Problems of requirements
    "StrictDoc cannot read this document: a line is neither a node nor a field, or a text has no end (<<<).":
        "StrictDoc kann dieses Dokument nicht lesen: Eine Zeile ist weder Knoten noch Feld, oder ein Text hat kein Ende (<<<).",
    "The UID {0} also exists at {1}.":
        "Die UID {0} gibt es auch in {1}.",
    "{0} names {1} as {2}, but {1} does not exist.":
        "{0} nennt {1} als {2}, aber {1} gibt es nicht.",
    "The parents form a circle: {0}.":
        "Die Parents bilden einen Kreis: {0}.",
    "{0} has no parent, although requirements of this level need one.":
        "{0} hat keinen Parent, obwohl Anforderungen dieser Ebene einen brauchen.",
    "{0} has no parent any more. Before the change it was {1}.":
        "{0} hat keinen Parent mehr. Vor der Änderung war es {1}.",
    "No code names {0} any more. Before the change it was {1}.":
        "Kein Code nennt {0} noch. Vor der Änderung war es {1}.",
    "{0} still has the status {1}, so nobody has approved it yet, but there is already code for it.":
        "{0} hat noch den Status {1}, ist also nicht freigegeben, aber es gibt schon Code dafür.",
    "This file names {0} requirements for all of its code, more than {1}. Markers at the functions say where each is fulfilled.":
        "Diese Datei nennt {0} Anforderungen für ihren ganzen Code, mehr als {1}. Marker an den Funktionen sagen, wo jede erfüllt ist.",
    "One place names {0} requirements, more than {1}. It probably does too much.":
        "Eine Stelle nennt {0} Anforderungen, mehr als {1}. Sie macht vermutlich zu viel.",
    "{0} has {1} places in the code, more than {2}. It is probably too coarse and should be split.":
        "{0} hat {1} Stellen im Code, mehr als {2}. Die Anforderung ist vermutlich zu grob und sollte geteilt werden.",
    "The marker for {0} covers a single line in the function {1}. With scope=function, it says more.":
        "Der Marker für {0} deckt eine einzelne Zeile in der Funktion {1} ab. Mit scope=function sagt er mehr.",
    "The marker for {0} covers a block in the function {1}, which only has {2} lines. Up to {3} lines, scope=function says more.":
        "Der Marker für {0} deckt einen Block in der Funktion {1} ab, die nur {2} Zeilen hat. Bis {3} Zeilen sagt scope=function mehr.",
    "The marker for {0} covers a block of {2} lines in the function {1}, fewer than {3}. A larger block or scope=function says more.":
        "Der Marker für {0} deckt einen Block von {2} Zeilen in der Funktion {1} ab, weniger als {3}. Ein größerer Block oder scope=function sagt mehr.",
    "The code names the requirement {0}, which does not exist.":
        "Der Code nennt die Anforderung {0}, die es nicht gibt.",
}

_GAP = re.compile(r"\{\d*\}")
#: What must stand in the translation as it is: code, links and names in quotes.
_KEPT = re.compile(r"`[^`]*`|\[[^\]]*\]\([^)]*\)|(?<=\")[^\"]+(?=\")")

_SYSTEM = "You translate the fixed texts of a service that reviews pull requests on GitHub with a language model."
_TASK = """Translate every text into {language}, short and plain, in the words that developers use in this language.

- They are headings, cells of tables, names of states and sentences. "{{0}} open" and "new" count findings, "high" \
and "low" are severities, "ran" and "not installed" are states of a static analyser.
- Gaps like {{0}} stay, each exactly once. They may change places.
- What stands between backticks, links in Markdown and names of permissions in quotes stay as they are, and so do \
ClawDigger, GitHub and StrictDoc.
- No line breaks, no HTML, and no words that explain the translation.
"""
_SCHEMA: dict[str, Any] = {
    "type": "object", "additionalProperties": False, "required": ["texts"],
    "properties": {"texts": {"type": "array", "items": {
        "type": "object", "additionalProperties": False, "required": ["number", "text"],
        "properties": {"number": {"type": "integer"}, "text": {"type": "string"}}}}},
}


class Texts:
    """The fixed texts in one language. What ``known`` does not contain stays English."""

    def __init__(self, language: str, known: Mapping[str, str] | None = None) -> None:
        self.language = language
        self.german = language.lower().startswith(("german", "deutsch"))
        self._known = _GERMAN if self.german else known or {}

    def __call__(self, text: str, *values: object) -> str:
        return self._known.get(text, text).format(*values)

    @property
    def missing(self) -> list[str]:
        """The texts that need a translation."""
        if self.german or self.language.lower().startswith("english"):
            return []
        return [text for text in _GERMAN if text not in self._known]

    def number(self, value: float, digits: int = 0) -> str:
        text = f"{value:,.{digits}f}"
        return text.translate(str.maketrans(",.", ".,")) if self.german else text


def translate(provider: Provider, language: str, texts: list[str]) -> dict[str, str]:
    """A translation for each of ``texts``: the English one if the answer does not fit. Raises ``ProviderError``."""
    numbered = [_numbered(text) for text in texts]
    material = json.dumps([{"number": number, "text": text} for number, text in enumerate(numbered)], ensure_ascii=False)
    answer = provider.ask(_SYSTEM, material, _TASK.format(language=language), [], _SCHEMA)
    given = {item["number"]: item["text"].strip() for item in answer.data["texts"]}
    return {text: given[number] if _fits(numbered[number], given.get(number, "")) else text
            for number, text in enumerate(texts)}


def _numbered(text: str) -> str:
    """With numbers in the gaps, because the order of words differs between languages."""
    count = iter(range(100))
    return re.sub(r"\{\}", lambda _: f"{{{next(count)}}}", text)


def _fits(text: str, translated: str) -> bool:
    """Whether the translation cannot break the format or Markdown around it."""
    rest = _GAP.sub("", translated)
    return (bool(translated) and len(translated) <= 3 * len(text) + 40
            and sorted(_GAP.findall(text)) == sorted(_GAP.findall(translated))
            and all(kept in translated for kept in _KEPT.findall(text))
            and all(rest.count(sign) == _GAP.sub("", text).count(sign) for sign in "`[]|")
            and ('"' in text or '"' not in rest)  # some stand in attributes of HTML
            and not re.search(r"[{}<>@\\\x00-\x1f]|https?:", rest))
