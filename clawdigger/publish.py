"""Writes the reviewer's guide and the review as text for GitHub.

The model has read text of strangers, so its answers may contain what a stranger
wants to see here. ``safe`` takes away what has an effect on GitHub: mentions,
links, images and HTML.

@relation(REV-006, REV-007, REV-014, scope=file)
"""

from __future__ import annotations

import re
from collections import Counter
from collections.abc import Iterable, Mapping
from typing import Any

from clawdigger.platform import Placed, Remark

#: GitHub refuses comments with more than 65536 characters.
MAX_BODY = 60_000
#: Characters of one text and of one title or cell. ``safe`` makes them at most five times as long.
MAX_TEXT = 4_000
MAX_LINE = 300
MAX_TREE = 150
MAX_FILES = 10  # for one part of the change
GUIDE_MARK = "<!-- clawdigger:guide -->"
FIXED_MARK = "<!-- clawdigger:fixed -->"
_HOME = "https://github.com/the78mole/ClawDiggerTunnelVision"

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
    "Review of commit {}": "Review zu Commit {}",
    "Not on lines that the change shows": "Nicht auf Zeilen, die in der Änderung stehen",
    "Only the part since commit {} was reviewed.": "Geprüft wurde nur der Teil seit Commit {}.",
    "Fixed since the last review": "Seit der letzten Prüfung behoben", "Fixed with commit {}": "Behoben mit Commit {}",
    "The finding": "Der Befund", "{} of them from earlier reviews": "davon {} aus früheren Prüfungen",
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


def _details(title: str, body: str) -> str:
    return f"\n<details><summary>{title}</summary>\n\n{body}\n\n</details>"


def guide(review: Mapping[str, Any], described: Mapping[str, Any] | None, language: str) -> str:
    """The comment that every later review of the pull request replaces. ``review`` is from ``output.data``."""
    t = Texts(language)
    findings = review["findings"]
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
        stand = sum(bool(found.get("origin")) for found in findings)
        lines += ["", t("Only the part since commit {} was reviewed.", review["since"][:12])
                  + (f" {t('Findings')}: {t('{} of them from earlier reviews', stand)}." if stand else "")]
    blocks = []
    if fixed := review.get("fixed"):
        blocks.append(f"\n### {t('Fixed since the last review')}\n")
        blocks += [f"- ✓ **{_line(item['finding']['title'])}** ({_code(item['finding']['path'])})"
                   + (f": {_line(item['reason'])}" if item["reason"] else "") for item in fixed]
    if described and described["parts"]:
        blocks.append(f"\n### {t('In this order')}\n")
        for number, part in enumerate(described["parts"], 1):
            paths = ", ".join(_code(path) for path in part["files"][:MAX_FILES])
            text = safe(" ".join(part["text"].split()))
            blocks.append(f"{number}. **{_line(part['title'])}:** {text}" + (f"<br>{paths}" if paths else ""))
    if review["reports"]:
        head = " | ".join(t(name) for name in ("Analyser", "Files", "State", "Messages", "Confirmed"))
        rows = [f"| {_cell(report['tool'])} | {report['files']} | {_cell(t_state(report['state'], t))} "
                f"| {len(report['messages'])} | {sum(found['analyser'] == report['tool'] and not found.get('origin') for found in findings)} |"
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
    return f"<!-- clawdigger:review:{job} -->"


def new_findings(data: Mapping[str, Any], written: int) -> list[Mapping[str, Any]]:
    """The findings that no review up to job ``written`` has brought into the pull request."""
    return [found for found in data["findings"] if not _stands(found, written)]


def _stands(found: Mapping[str, Any], written: int) -> bool:
    origin = found.get("origin")
    return bool(origin) and origin["job"] <= written


def fixed_remarks(data: Mapping[str, Any], remarks: Iterable[Placed], language: str) -> list[tuple[int, str]]:
    """Comments of this service on findings that are fixed now: their ID and their new text.

    @relation(REV-005, PROP-015, scope=function)
    """
    t = Texts(language)
    left = sorted(remarks, key=lambda remark: remark.text.startswith(FIXED_MARK))  # those last
    changed = []
    for item in data.get("fixed", ()):
        found = item["finding"]
        origin = found["origin"]
        same = [remark for remark in left if f": {_line(found['title'])}**\n" in f"{remark.text}\n"
                and remark.path in (origin["path"], found["path"])]
        if not same:
            continue  # it stands in the text of the review, or somebody has deleted it
        chosen = next((remark for remark in same if remark.line == origin["line"]), same[0])
        left.remove(chosen)
        if chosen.text.startswith(FIXED_MARK):
            continue  # by an attempt that was interrupted
        reason = f": {_line(item['reason'])}" if item["reason"] else ""
        changed.append((chosen.id, "\n".join([
            FIXED_MARK, f"**✓ {t('Fixed with commit {}', data['head'][:12])}**{reason}",
            _details(t("The finding"), _finding(found, t))])))
    return changed


def review(data: Mapping[str, Any], job: int, visible: Mapping[str, set[int]], language: str,
           written: int = 0) -> tuple[str, list[Remark]]:
    """Text of the review and its remarks on lines. ``visible`` are the lines that GitHub shows in the change."""
    t = Texts(language)
    remarks: list[Remark] = []
    others: list[str] = []
    for found in new_findings(data, written):
        text = _finding(found, t)
        if found["line"] in visible.get(found["path"], ()):
            remarks.append(Remark(found["path"], found["line"], text))
        else:
            others.append(f"{'\n---\n\n' if others else ''}{_code(found['path'])}, {found['line']}\n\n{text}")
    lines = [review_mark(job), f"**{t('Review of commit {}', data['head'][:12])}**"]
    if others:
        lines += ["", f"### {t('Not on lines that the change shows')}", "", *_fitting(others, MAX_BODY, t)]
    return "\n".join(lines), remarks


def _finding(found: Mapping[str, Any], t: Texts) -> str:
    level = t(found["severity"]) if found["kind"] == "defect" else t("Clean code")
    lines = [f"**{level}: {_line(found['title'])}**"]
    if found["text"] != found["title"]:
        lines += ["", safe(found["text"])]
    source = [_code(found["rule"])] if found["rule"] else []
    if found["search"] == 0:
        source.append(t("Found by a fixed check, without the model."))
    elif found["analyser"]:
        source.append(t("First reported by {}.", _line(found["analyser"])))
    if source:
        lines += ["", f"<sub>{' '.join(source)}</sub>"]
    return "\n".join(lines)
