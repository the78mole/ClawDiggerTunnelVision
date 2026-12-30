"""Writes the reviewer's guide and the review as text for GitHub.

The model has read text of strangers, so its answers may contain what a stranger
wants to see here. ``safe`` takes away what has an effect on GitHub: mentions,
links, images and HTML.

@relation(REV-006, REV-007, REV-014, scope=file)
"""

from __future__ import annotations

import html
import re
from collections import Counter
from collections.abc import Iterable, Mapping
from dataclasses import dataclass
from typing import Any
from urllib.parse import quote

from clawdigger.platform import Check, Conversation, Placed, Remark
from clawdigger.review import SEVERITIES

#: GitHub refuses comments with more than 65536 characters.
MAX_BODY = 60_000
#: Characters of one text and of one title or cell. ``safe`` makes them at most five times as long.
MAX_TEXT = 4_000
MAX_LINE = 300
MAX_TREE = 150
MAX_FILES = 10  # for one part of the change
GUIDE_MARK = "<!-- clawdigger:guide -->"
REVIEW_MARK = "<!-- clawdigger:review:"
FIXED_MARK = "<!-- clawdigger:fixed -->"

#: The conversation of the fixed finding was closed. If it is open all the same, a person has opened it again.
CLOSED_MARK = "<!-- clawdigger:closed -->"
_HOME = "https://github.com/the78mole/ClawDiggerTunnelVision"
#: Pictures of the levels, from this repository. Without access to it, GitHub shows their names.
BADGES = "https://raw.githubusercontent.com/the78mole/ClawDiggerTunnelVision/main/docs/badges"

_GERMAN = {
    "Reviewer's guide": "Reviewer's Guide", "No blocking finding": "Kein blockierender Befund",
    "Blocking findings: {}": "Blockierende Befunde: {}", "Findings": "Befunde", "none": "keine",
    "Clean code remarks": "Hinweise zu Clean Code",
    "This is only a hint, not an approval.": "Das ist nur ein Hinweis, keine Freigabe.",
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
    "You may not start a deep review here.": "Ein tiefes Review darfst du hier nicht starten.",
    "Commands, each at the beginning of a line:": "Befehle, jeweils am Anfang einer Zeile:",
    "review what is new": "Neues prüfen", "the whole change again with the better model": "die ganze Änderung noch einmal mit dem besseren Modell",
    "also beyond the limits": "auch über die Limits hinaus", "write the guide again": "den Guide neu schreiben",
    "close all conversations of this bot": "alle Unterhaltungen dieses Bots schließen",
    "No review: {}.": "Kein Review: {}.", "The review waits about {} h: {}.": "Das Review wartet rund {} h: {}.",
    "`{}` starts it all the same.": "`{}` startet es trotzdem.",
    "The review waits": "Das Review wartet", "It starts by itself.": "Es startet von selbst.",
    "An attempt failed. The next one starts by itself.": "Ein Versuch ist fehlgeschlagen. Der nächste startet von selbst.",
    "The review is running": "Das Review läuft", "The result comes into the pull request.": "Das Ergebnis kommt in den Pull Request.",
    "The review is finished and is being written": "Das Review ist fertig und wird geschrieben", "No review": "Kein Review",
    "Replaced by a newer review": "Durch ein neueres Review ersetzt",
    "The review failed": "Das Review ist fehlgeschlagen",
    "The review could not be written": "Das Review ließ sich nicht schreiben",
    "The log of the service has the reason.": "Den Grund nennt das Log des Dienstes.",
    "The rest is cut off.": "Der Rest ist abgeschnitten.", "{} more lines": "{} weitere Zeilen",
}


class Texts:
    """The fixed texts in the language of the review: German, or else English."""

    def __init__(self, language: str) -> None:
        self.german = language.lower().startswith(("german", "deutsch"))

    def __call__(self, text: str, *values: object) -> str:
        return (_GERMAN.get(text, text) if self.german else text).format(*values)

    def number(self, value: float, digits: int = 0) -> str:
        text = f"{value:,.{digits}f}"
        return text.translate(str.maketrans(",.", ".,")) if self.german else text


def safe(text: str) -> str:
    """Keeps paragraphs, lists, emphasis and code, and takes the effect from everything else.

    The result must never be cut: the rest of a piece of code could come alive.
    """
    text = re.sub(r"\r\n?", "\n", text)
    if len(text) > MAX_TEXT:
        text = f"{text[:MAX_TEXT]} …"
    parts = re.split(r"(^```[^\n`]*\n.*?\n```$|`[^`\n]+`)", text, flags=re.DOTALL | re.MULTILINE)
    return "".join((_block(part) if part.startswith("```") else part) if number % 2 else _harmless(part)
                   for number, part in enumerate(parts))


def _block(text: str) -> str:
    """A block of code that nothing inside can end."""
    language, body = text[3:-3].split("\n", 1)
    known = language if re.fullmatch(r"[\w+-]*", language) else ""
    return f"```{known}\n" + body.replace("```", "'''") + "```"


def _harmless(text: str) -> str:
    text = text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;").replace("`", "'")
    # An invisible space after the first character is enough against links, mentions and references.
    text = re.sub(r"(?i)(https?|ftp|mailto|xmpp|www)(?=[:.])", "\\1\u200b", text)
    text = re.sub(r"[@#](?=\w)", "\\g<0>\u200b", text)
    # Not with a backslash, because the text could bring one along that takes the effect from it.
    return text.translate({ord(sign): f"&#{ord(sign)};" for sign in "\\[]~"})


def _line(text: str) -> str:
    """In one line, for headings and lists."""
    return safe(_short(text))


def _cell(text: str) -> str:
    return _line(text).replace("|", "\\|")


def _short(text: str) -> str:
    text = " ".join(text.split())
    return text if len(text) <= MAX_LINE else f"{text[:MAX_LINE]} …"


def _code(text: str) -> str:
    return f"`{_short(text).replace('`', "'")}`"


def _fitting(blocks: Iterable[str], room: int, t: Texts) -> list[str]:
    """As many whole blocks from the start as there is room for."""
    chosen: list[str] = []
    for block in blocks:
        room -= len(block) + 1
        if room < 0:
            return [*chosen, "", t("The rest is cut off.")]
        chosen.append(block)
    return chosen


def _blocking(findings: Iterable[Mapping[str, Any]]) -> int:
    return sum(found["kind"] == "defect" and found["severity"] != "low" for found in findings)


def _details(title: str, body: str, unfolded: bool = False) -> str:
    return f"\n<details{' open' if unfolded else ''}><summary>{title}</summary>\n\n{body}\n\n</details>"


def guide(review: Mapping[str, Any], described: Mapping[str, Any] | None, language: str,
          found: Iterable[Entry] | None = None) -> str:
    """The comment that every later review of the pull request replaces. ``review`` is from ``output.data``.

    Findings that a person has closed do not count. ``found`` tells which ones.
    """
    t = Texts(language)
    findings = review["findings"] if found is None else [entry.found for entry in found if entry.pending]
    # The result and the cost always have their place. The rest gets what they leave.
    lines = [GUIDE_MARK, f"## {t('Reviewer\'s guide')}", ""]
    if described:
        lines += [safe(described["summary"]), ""]
        if described["cut"]:
            lines += [t("The description covers only the first part of this large change."), ""]
    else:
        lines += [t("There is no description, because the model gave no answer."), ""]
    blocking = _blocking(findings)
    verdict = f"✗ {t('Blocking findings: {}', blocking)}" if blocking else f"✓ {t('No blocking finding')}"
    levels = Counter(found["severity"] for found in findings if found["kind"] == "defect")
    counts = ", ".join(f"{levels[level]} {t(level)}" for level in ("critical", "high", "medium", "low") if levels[level])
    remarks = sum(found["kind"] == "clean_code" for found in findings)
    lines += [f"**{verdict}.** {t('Findings')}: {counts or t('none')}. {t('Clean code remarks')}: {remarks}. "
              f"{t('This is only a hint, not an approval.')}"]
    if review.get("since"):
        lines += ["", t("Only the part since commit {} was reviewed.", review["since"][:12])]
    blocks = []
    if described and described["parts"]:
        blocks.append(f"\n### {t('In this order')}\n")
        for number, part in enumerate(described["parts"], 1):
            paths = ", ".join(_code(path) for path in part["files"][:MAX_FILES])
            text = safe(" ".join(part["text"].split()))
            blocks.append(f"{number}. **{_line(part['title'])}:** {text}" + (f"<br>{paths}" if paths else ""))
    if review["reports"]:
        head = " | ".join(t(name) for name in ("Analyser", "Files", "State", "Messages", "Confirmed"))
        rows = [f"| {_cell(report['tool'])} | {report['files']} | {_cell(t_state(report['state'], t))} "
                f"| {len(report['messages'])} | {sum(found['analyser'] == report['tool'] and not found.get('origin') for found in review['findings'])} |"
                for report in review["reports"]]
        table = "\n".join([f"| {head} |", "| --- | --: | --- | --: | --: |", *rows])
        blocks.append(_details(t("Static analysers"), table))
    if tree := review.get("requirements"):
        shown = [line.replace("`", "'").replace("\r", " ")[:MAX_LINE] for line in tree[:MAX_TREE]]
        if len(tree) > MAX_TREE:
            shown.append(t("{} more lines", len(tree) - MAX_TREE))
        blocks.append(_details(t("Requirements"), "\n".join(["```text", *shown, "```"])))
    usage = Counter(review["usage"])
    if described:
        usage.update(described.get("usage", {}))
    models = ", ".join(dict.fromkeys(_code(name) for name in (review["model"], *([described["model"]] if described else []))))
    dollars = review["cost"] + (described["dollars"] if described else 0.0)
    end = ["", "---", "<sub>" + t(
        "Commit {}, {} reviewed lines, {} $, {} input tokens ({} from the cache), {} output tokens, model {}.",
        review["head"][:12], t.number(review["reviewed_lines"]), t.number(dollars, 2),
        t.number(usage["input"] + usage["cache_write"] + usage["cache_read"]), t.number(usage["cache_read"]),
        t.number(usage["output"]), models),
        t("Written by [ClawDigger]({}) with a language model, which can be wrong.", _HOME) + "</sub>"]
    room = MAX_BODY - sum(len(line) + 1 for line in (*lines, *end))
    return "\n".join([*lines, *_fitting(blocks, room, t), *end])


def t_state(state: str, t: Texts) -> str:
    return t(state) if state in _GERMAN else state


def review_mark(job: int) -> str:
    return f"{REVIEW_MARK}{job} -->"


def new_findings(data: Mapping[str, Any], written: int) -> list[Mapping[str, Any]]:
    """The findings that no review up to job ``written`` has brought into the pull request."""
    return [found for found in data["findings"] if not _stands(found, written)]


def _stands(found: Mapping[str, Any], written: int) -> bool:
    origin = found.get("origin")
    return bool(origin) and origin["job"] <= written


def _finding_mark(found: Mapping[str, Any], job: int = 0, number: int = 0) -> str:
    """Names a finding by the review that found it and its place there. ``job`` and ``number`` are for a new one."""
    origin = found.get("origin") or {"job": job, "number": number}
    return f"<!-- clawdigger:finding:{origin['job']}-{origin['number']} -->" if "number" in origin else ""


_MARKED = re.compile(rf"(?:{re.escape(FIXED_MARK)}\n)?(<!-- clawdigger:finding:\d+-\d+ -->)")


def _comment_of(found: Mapping[str, Any], mark: str, remarks: Iterable[Placed]) -> Placed | None:
    """The comment on a line that belongs to a finding.

    ``None``: it stands in the text of a review, or somebody has deleted it.
    """
    origin = found.get("origin") or found
    for remark in remarks:
        if match := _MARKED.match(remark.text):
            if match[1] == mark:
                return remark
        # Comments of the first version have no mark. Their place is that of the first review.
        elif (remark.path, remark.line) == (origin["path"], origin["line"]) and (
                f": {_line(found['title'])}**\n" in f"{remark.text}\n" or f"<b>{_html(found['title'])}</b>" in remark.text):
            return remark
    return None


@dataclass(frozen=True)
class Entry:
    """A finding as it stands in the pull request."""

    found: Mapping[str, Any]
    state: str  # "new", "open", "fixed" or "closed": by a person on GitHub
    remark: Placed | None = None  # its comment on a line
    commit: str = ""  # that fixed it
    reason: str = ""
    by: str = ""
    mark: str = ""  # hidden name in its comment

    @property
    def pending(self) -> bool:
        return self.state in ("new", "open")


def entries(data: Mapping[str, Any], job: int, earlier: Iterable[tuple[str, Mapping[str, Any]]],
            placed: Iterable[Placed], conversations: Mapping[int, Conversation], written: int) -> list[Entry]:
    """All findings of the pull request, the open ones first.

    ``earlier`` are the commits and findings that were fixed before, and ``placed`` the comments of this
    service.

    @relation(REV-005, REV-007, scope=function)
    """
    left = list(placed)

    def take(found: Mapping[str, Any], mark: str) -> Placed | None:
        remark = _comment_of(found, mark, left)
        if remark:
            left.remove(remark)
        return remark

    def fixed(item: Mapping[str, Any], commit: str) -> Entry:
        mark = _finding_mark(item["finding"])
        return Entry(item["finding"], "fixed", take(item["finding"], mark), commit, item["reason"], mark=mark)

    before = [fixed(item, commit) for commit, item in earlier]
    now = [fixed(item, data["head"]) for item in data.get("fixed", ())]
    found = []
    for number, finding in enumerate(data["findings"]):
        mark = _finding_mark(finding, job, number)
        remark = take(finding, mark)
        talk = conversations.get(remark.id) if remark else None
        if talk and talk.closed:
            found.append(Entry(finding, "closed", remark, by=talk.by, mark=mark))
        else:
            found.append(Entry(finding, "open" if _stands(finding, written) else "new", remark, mark=mark))
    return [*(entry for entry in found if entry.pending), *(entry for entry in found if not entry.pending), *now, *before]


def remark(entry: Entry, language: str, closed: bool = False) -> str:
    """Text of a comment on a line: unfolded as long as the finding is open.

    ``closed``: whether the conversation of the fixed finding is closed.

    @relation(REV-005, PROP-015, scope=function)
    """
    mark = f"{entry.mark}\n" if entry.mark else ""
    text = _shown(entry, Texts(language))
    if entry.state != "fixed":
        return mark + text
    # A comment on a file only names its line in the text.
    place = _PLACE.search(entry.remark.text.partition("<details")[0]) if entry.remark and not entry.remark.line else None
    return f"{FIXED_MARK}\n{mark}{f'{CLOSED_MARK}\n' if closed else ''}{f'{place[0]}\n\n' if place else ''}{text}"


def _shown(entry: Entry, t: Texts) -> str:
    if entry.state != "fixed":
        return _folded(entry.found, t)
    return _folded(entry.found, t, t("Fixed with commit {}", entry.commit[:12])
                   + (f": {_line(entry.reason)}" if entry.reason else ""))


def new_remarks(data: Mapping[str, Any], job: int, visible: Mapping[str, set[int]], shown: Iterable[Entry], written: int,
                language: str) -> list[Remark]:
    """Comments for the new findings on ``visible`` lines, which are those that GitHub shows in the change.

    Without what stands there already as a comment on the file, if the review after it could not be written.
    """
    there = {entry.mark for entry in shown if entry.remark}
    return [Remark(found["path"], found["line"], remark(Entry(found, "new", mark=_finding_mark(found, job, number)), language))
            for number, found in enumerate(data["findings"])
            if not _stands(found, written) and _finding_mark(found, job, number) not in there
            and found["line"] in visible.get(found["path"], ())]


#: Where the finding of a comment on a file is.
_PLACE = re.compile(r"^\[[^\]\n]*\]\([^)\n]*/blob/[^)\n]*\).*$", re.MULTILINE)


def file_remarks(data: Mapping[str, Any], job: int, visible: Mapping[str, set[int]], shown: Iterable[Entry], written: int,
                 repository: str, language: str) -> list[Remark]:
    """Comments on the file for the new findings on lines that GitHub does not show and takes no comment for.

    Without what stands there already after an interruption. ``repository`` is its address.

    @relation(REV-046, scope=function)
    """
    t = Texts(language)
    there = {entry.mark for entry in shown if entry.remark}
    remarks = []
    for number, found in enumerate(data["findings"]):
        path, line, mark = found["path"], found["line"], _finding_mark(found, job, number)
        if _stands(found, written) or mark in there or path not in visible or line in visible[path]:
            continue
        place = f"{repository}/blob/{data['head']}/{quote(path)}#L{line}"
        remarks.append(Remark(path, 0, f"{mark}\n[{t('line {}', line)}]({place}), "
                              f"{t('not in the part of the change that GitHub shows')}\n\n{_shown(Entry(found, 'new'), t)}"))
    return remarks


_SIGNS = {"Changes recommended": "🔴", "Only small remarks": "🟡", "No open findings": "🟢"}


def result(pending: list[Entry]) -> str:
    """The result in one of the texts from ``_SIGNS``."""
    if _blocking(entry.found for entry in pending):
        return "Changes recommended"
    return "Only small remarks" if pending else "No open findings"


def check(row: Mapping[str, Any], language: str) -> Check | None:
    """What a row of ``Store.checks`` looks like among the checks of the commit. ``None``: it has no place there.

    It never blocks a merge, and errors are not named, because their texts are meant for the log.

    @relation(REV-044, scope=function)
    """
    t = Texts(language)
    newer = Check("completed", "skipped", t("Replaced by a newer review"), t("Replaced by a newer review"))
    log = t("The log of the service has the reason.")
    state, post = row["state"], row["post"]
    if state == "waiting":
        text = t("An attempt failed. The next one starts by itself.") if row["attempts"] else (
            safe(row["reason"]) or t("It starts by itself."))
        return Check("queued", "", t("The review waits"), text)
    if state in ("running", "batch"):
        return Check("in_progress", "", t("The review is running"), t("The result comes into the pull request."))
    if state in ("skipped", "refused"):
        return Check("completed", "skipped" if state == "skipped" else "neutral", t("No review"), safe(row["reason"]))
    if state == "superseded":
        return newer
    if state == "failed":
        return Check("completed", "neutral", t("The review failed"), log)
    if row["verdict"]:
        conclusion = "neutral" if row["verdict"] == "Changes recommended" else "success"
        return Check("completed", conclusion, t(row["verdict"]),
                     f"{t('Open findings: {}', row['pending'])}. {t('This is only a hint, not an approval.')}")
    if post == "waiting":
        return Check("in_progress", "", t("The review is finished and is being written"),
                     t("The result comes into the pull request."))
    if post == "failed":
        return Check("completed", "neutral", t("The review could not be written"), log)
    return newer if post == "superseded" else None


def overview(data: Mapping[str, Any], found: Iterable[Entry], pull: str, language: str,
             writing: Iterable[Remark] = ()) -> str:
    """Text of the newest review: the result, a list of all findings, and in full those without a comment on a line.

    @relation(REV-042, scope=function)

    ``pull`` is the address of the pull request. The comments of ``writing`` have no address yet.
    """
    t = Texts(language)
    found = list(found)
    pending = [entry for entry in found if entry.pending]
    done = [entry for entry in found if not entry.pending]
    on_lines = {(comment.path, comment.line, comment.text) for comment in writing}
    verdict = f"{_SIGNS[result(pending)]} {t(result(pending))}"
    new = sum(entry.state == "new" for entry in pending)
    counts = [t("{} open", len(pending)) + (f" ({t('{} new', new)})" if new else ""), t("{} done", len(done))]
    lines = [f"### {verdict}", "", f"{t('Findings')}: {', '.join(counts)}. {t('Commit')} {data['head'][:12]}. "
             + t("This is only a hint, not an approval.")]
    if data.get("since"):
        lines += ["", t("Only the part since commit {} was reviewed.", data["since"][:12])]
    for title, chosen, room in ((t("Open findings: {}", len(pending)), pending, 25_000),
                                (t("Done: {}", len(done)), done, 10_000)):
        if chosen:
            items = _fitting([_item(entry, pull, t) for entry in chosen], room, t)
            lines.append(_details(f"<b>{title}</b>", "\n".join(items), unfolded=chosen is pending))
    # The fixed ones, too: their text stood in an earlier review, which now only points to this one.
    alone = [entry for entry in (*pending, *done) if entry.remark is None
             and (entry.found["path"], entry.found["line"], remark(entry, language)) not in on_lines]
    if alone:
        lines += ["", f"#### {t('Without a comment of its own')}", ""]
        lines += _fitting([f"{_code(entry.found['path'])}, {t('line {}', entry.found['line'])}\n\n{_shown(entry, t)}\n"
                           for entry in alone], MAX_BODY - 40_000, t)
    return "\n".join(lines)


def replaced(address: str, language: str) -> str:
    """Text of an earlier review. The newest one has the list."""
    return f"[{Texts(language)('The list of findings is in the newest review.')}]({address})"


def _item(entry: Entry, pull: str, t: Texts) -> str:
    title = _line(entry.found["title"])
    if entry.remark:
        title = f"[{title}]({pull}#discussion_r{entry.remark.id})"
    if entry.state == "fixed":
        note = t("Fixed with commit {}", entry.commit[:12]) + (f": {_line(entry.reason)}" if entry.reason else "")
    elif entry.state == "closed":
        note = t("closed by {}", _code(entry.by)) if entry.by else t("closed by hand")
    else:
        note = t("new") if entry.state == "new" else t("still open")
    return f"- {_badge(entry.found, t)} {title} · {note}"


def _badge(found: Mapping[str, Any], t: Texts) -> str:
    level = found["severity"] if found["kind"] == "defect" else "clean-code"
    name = t(level) if level in SEVERITIES else t("Clean code")
    return f'<img src="{BADGES}/{"de" if t.german else "en"}-{level}.png" alt="{name}" height="20" align="top">'


def _folded(found: Mapping[str, Any], t: Texts, fixed: str = "") -> str:
    """The finding in a block that can be folded. With the note ``fixed`` it is folded and says so."""
    lines = [safe(found["text"])] if found["text"] != found["title"] else []
    source = [_code(found["rule"])] if found["rule"] else []
    if found["search"] == 0:
        source.append(t("Found by a fixed check, without the model."))
    elif found["analyser"]:
        source.append(t("First reported by {}.", _line(found["analyser"])))
    if fixed:
        lines = [f"**{fixed}**" if "`" not in fixed else fixed, *lines]
    if source:
        lines.append(f"<sub>{' '.join(source)}</sub>")
    title = f"{'✓ ' if fixed else ''}{_badge(found, t)} <b>{_html(found['title'])}</b>"
    return _details(title, "\n\n".join(lines), unfolded=not fixed).lstrip("\n")


def _html(text: str) -> str:
    """One line for the title of a block that can be folded, where Markdown has no effect."""
    parts = re.split(r"`([^`]+)`", _short(text))
    return "".join(f"<code>{html.escape(part)}</code>" if number % 2 else _harmless(part)
                   for number, part in enumerate(parts))
