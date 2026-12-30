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

from clawdigger.platform import Remark

#: GitHub refuses comments with more than 65536 characters.
MAX_BODY = 60_000
MAX_TREE = 150
GUIDE_MARK = "<!-- clawdigger:guide -->"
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
    """Keeps paragraphs, lists, emphasis and code, and takes the effect from everything else."""
    parts = re.split(r"(^```[^\n`]*\n.*?\n```$|`[^`\n]+`)", text, flags=re.DOTALL | re.MULTILINE)
    return "".join((_block(part) if part.startswith("```") else part) if number % 2 else _harmless(part)
                   for number, part in enumerate(parts))


def _block(text: str) -> str:
    """A block of code that nothing inside can end."""
    return "```" + text[3:-3].replace("```", "'''") + "```"


def _harmless(text: str) -> str:
    text = text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;").replace("`", "'")
    # An invisible space after the first character is enough against links, mentions and references.
    text = re.sub(r"(?i)\b(https?|ftp|mailto|www)(?=[:.])", "\\1\u200b", text)
    text = re.sub(r"[@#](?=\w)", "\\g<0>\u200b", text)
    # Not with a backslash, because the text could bring one along that takes the effect from it.
    return text.translate({ord(sign): f"&#{ord(sign)};" for sign in "\\[]"})


def _line(text: str) -> str:
    """In one line, for headings and tables."""
    return safe(" ".join(text.split())).replace("|", "\\|")


def _code(text: str) -> str:
    text = " ".join(text.split()).replace("`", "'")
    return f"`{text}`"


def _cut(text: str, t: Texts) -> str:
    return text if len(text) <= MAX_BODY else f"{text[:MAX_BODY]}\n\n{t('The rest is cut off.')}"


def _blocking(findings: Iterable[Mapping[str, Any]]) -> int:
    return sum(found["kind"] == "defect" and found["severity"] != "low" for found in findings)


def _details(title: str, body: str) -> list[str]:
    return ["", f"<details><summary>{title}</summary>", "", body, "", "</details>"]


def guide(review: Mapping[str, Any], described: Mapping[str, Any] | None, language: str) -> str:
    """The comment that every later review of the pull request replaces. ``review`` is from ``output.data``."""
    t = Texts(language)
    findings = review["findings"]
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
    if described and described["parts"]:
        lines += ["", f"### {t('In this order')}", ""]
        for number, part in enumerate(described["parts"], 1):
            paths = ", ".join(_code(path) for path in part["files"])
            lines.append(f"{number}. **{_line(part['title'])}:** {_line(part['text'])}" + (f"<br>{paths}" if paths else ""))
    if review["reports"]:
        head = " | ".join(t(name) for name in ("Analyser", "Files", "State", "Messages", "Confirmed"))
        rows = [f"| {_line(report['tool'])} | {report['files']} | {_line(t_state(report['state'], t))} "
                f"| {len(report['messages'])} | {sum(found['analyser'] == report['tool'] for found in findings)} |"
                for report in review["reports"]]
        lines += _details(t("Static analysers"), "\n".join([f"| {head} |", "| --- | --: | --- | --: | --: |", *rows]))
    if tree := review.get("requirements"):
        shown = [line.replace("`", "'") for line in tree[:MAX_TREE]]
        if len(tree) > MAX_TREE:
            shown.append(t("{} more lines", len(tree) - MAX_TREE))
        lines += _details(t("Requirements"), "\n".join(["```text", *shown, "```"]))
    usage = review["usage"]
    models = ", ".join(dict.fromkeys(_code(name) for name in (review["model"], *([described["model"]] if described else []))))
    dollars = review["cost"] + (described["dollars"] if described else 0.0)
    lines += ["", "---", "<sub>" + t(
        "Commit {}, {} reviewed lines, {} $, {} input tokens ({} from the cache), {} output tokens, model {}.",
        review["head"][:12], t.number(review["reviewed_lines"]), t.number(dollars, 2),
        t.number(usage["input"] + usage["cache_write"] + usage["cache_read"]), t.number(usage["cache_read"]),
        t.number(usage["output"]), models),
        t("Written by [ClawDigger]({}) with a language model, which can be wrong.", _HOME) + "</sub>"]
    return _cut("\n".join(lines), t)


def t_state(state: str, t: Texts) -> str:
    return t(state) if state in _GERMAN else state


def review_mark(job: int) -> str:
    return f"<!-- clawdigger:review:{job} -->"


def review(data: Mapping[str, Any], job: int, visible: Mapping[str, set[int]], language: str) -> tuple[str, list[Remark]]:
    """Text of the review and its remarks on lines. ``visible`` are the lines that GitHub shows in the change."""
    t = Texts(language)
    remarks, others = [], []
    for found in data["findings"]:
        text = _finding(found, t)
        if found["line"] in visible.get(found["path"], ()):
            remarks.append(Remark(found["path"], found["line"], _cut(text, t)))
        else:
            others.append(f"{_code(found['path'] + ':' + str(found['line']))}\n\n{text}")
    lines = [review_mark(job), f"**{t('Review of commit {}', data['head'][:12])}**"]
    if others:
        lines += ["", f"### {t('Not on lines that the change shows')}", "", "\n\n---\n\n".join(others)]
    return _cut("\n".join(lines), t), remarks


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
