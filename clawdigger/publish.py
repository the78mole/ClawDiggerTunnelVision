"""Writes the reviewer's guide and the review as text for GitHub.

The model has read text of strangers, so its answers may contain what a stranger
wants to see here. ``safe`` takes away what has an effect on GitHub: mentions,
links, images and HTML.

@relation(REV-006, REV-007, REV-014, scope=file)
"""

from __future__ import annotations

import html
import json
import math
import re
from collections import Counter
from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass
from typing import Any
from urllib.parse import quote

from clawdigger import analysers
from clawdigger.openssf import NAMES, NOTES, STATES
from clawdigger.platform import Check, Conversation, Placed, Remark
from clawdigger.review import SEVERITIES
from clawdigger.settings import REPO_FILE, principle, principle_page
from clawdigger.store import CONFLICT, plain, waits_for_attempt
from clawdigger.texts import Texts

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


def guide(review: Mapping[str, Any], described: Mapping[str, Any] | None, t: Texts,
          found: Iterable[Entry] | None = None, overruled: str = "") -> str:
    """The comment that every later review of the pull request replaces. ``review`` is from ``output.data``.

    Findings that a person has closed do not count. ``found`` tells which ones.
    ``overruled`` is a second settings file, which has no effect.

    @relation(REV-106, scope=function)
    """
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
    lines += [(f"**{verdict}.** {t('Findings')}: {counts or t('none')}. {t('Clean code remarks')}: {remarks}. "
              f"{t('This is only a hint, not an approval.')}")]
    if overruled:
        lines += ["", "⚠️ " + t("This repository has two settings files. Only {} counts, and {} has no effect.",
                                _code(REPO_FILE), _code(overruled))]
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
    end = _footer(review, described, t)
    room = MAX_BODY - sum(len(line) + 1 for line in (*lines, *end))
    return "\n".join([*lines, *_fitting(blocks, room, t), *end])


def _footer(review: Mapping[str, Any], described: Mapping[str, Any] | None, t: Texts) -> list[str]:
    usage = Counter(review["usage"])
    if described:
        usage.update(described.get("usage", {}))
    models = ", ".join(dict.fromkeys(_code(name) for name in (review["model"], *([described["model"]] if described else []))))
    dollars = review["cost"] + (described["dollars"] if described else 0.0)
    return ["", "---", "<sub>" + t(
        "Commit {}, {} reviewed lines, {} $, {} input tokens ({} from the cache), {} output tokens, model {}.",
        review["head"][:12], t.number(review["reviewed_lines"]), t.number(dollars, 2),
        t.number(usage["input"] + usage["cache_write"] + usage["cache_read"]), t.number(usage["cache_read"]),
        t.number(usage["output"]), models),
        t("Written by [ClawDigger]({}) with a language model, which can be wrong.", _HOME) + "</sub>"]


def t_state(state: str, t: Texts) -> str:
    return t(state) if state in ("ran", "not installed") else state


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


def remark(entry: Entry, t: Texts, closed: bool = False) -> str:
    """Text of a comment on a line: unfolded as long as the finding is open.

    ``closed``: whether the conversation of the fixed finding is closed.

    @relation(REV-005, REV-118, scope=function)
    """
    mark = f"{entry.mark}\n" if entry.mark else ""
    text = _shown(entry, t)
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
                t: Texts) -> list[Remark]:
    """Comments for the new findings on ``visible`` lines, which are those that GitHub shows in the change.

    Without what stands there already as a comment on the file, if the review after it could not be written.
    """
    there = {entry.mark for entry in shown if entry.remark}
    return [Remark(found["path"], found["line"], remark(Entry(found, "new", mark=_finding_mark(found, job, number)), t))
            for number, found in enumerate(data["findings"])
            if not _stands(found, written) and _finding_mark(found, job, number) not in there
            and found["line"] in visible.get(found["path"], ())]


#: Where the finding of a comment on a file is.
_PLACE = re.compile(r"^\[[^\]\n]*\]\([^)\n]*/blob/[^)\n]*\).*$", re.MULTILINE)


def file_remarks(data: Mapping[str, Any], job: int, visible: Mapping[str, set[int]], shown: Iterable[Entry], written: int,
                 repository: str, t: Texts) -> list[Remark]:
    """Comments on the file for the new findings on lines that GitHub does not show and takes no comment for.

    Without what stands there already after an interruption. ``repository`` is its address.

    @relation(REV-046, scope=function)
    """
    there = {entry.mark for entry in shown if entry.remark}
    remarks = []
    for number, found in enumerate(data["findings"]):
        path, line, mark = found["path"], found["line"], _finding_mark(found, job, number)
        if _stands(found, written) or mark in there or path not in visible or line in visible[path]:
            continue
        if not line:  # It is about the whole file, and GitHub shows its name.
            remarks.append(Remark(path, 0, f"{mark}\n{_shown(Entry(found, 'new'), t)}"))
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


def _duration(seconds: float) -> str:
    """Coarse for a long time, so that the text does not change every minute."""
    minutes = max(1, math.ceil(seconds / 60))
    if minutes > 90:
        return f"{math.ceil(minutes / 60)} h"
    return f"{minutes if minutes <= 10 else 5 * math.ceil(minutes / 5)} min"


def _waits(row: Mapping[str, Any], t: Texts, now: float) -> str:
    """@relation(REV-055, scope=function)"""
    if row["ready_at"] <= now:  # Others are first. The job can be much older, from before a pause or while closed.
        return t("The review has been waiting for {}", _duration(now - row["ready_at"]))
    text = "Next attempt in about {}" if row["attempts"] or row["reason"] else "The review starts in about {}"
    return t(text, _duration(row["ready_at"] - now))


def _progress(row: Mapping[str, Any], t: Texts) -> tuple[str, str]:
    """Title and list of the steps, or nothing for a review that has not come so far.

    @relation(REV-056, scope=function)
    """
    if not row["progress"]:
        return "", ""
    found = json.loads(row["progress"])
    steps, done = [t(step) for step in found["steps"]], found["done"]
    lines = [f"- {'✅' if number < done else '▶️' if number == done else '▫️'} "
             + (f"**{step}**" if number == done else step) for number, step in enumerate(steps)]
    title = t("Step {} of {}: {}", done + 1, len(steps), steps[done])
    blocks = ["\n".join(lines), _candidates(row, t)]
    return title, "".join(f"{block}\n\n" for block in blocks if block)


def _candidates(row: Mapping[str, Any], t: Texts) -> str:
    """Titles of what this review has found, also of what was dropped. Without the findings of earlier reviews.

    @relation(REV-056, scope=function)
    """
    found = json.loads(row["progress"]) if row["progress"] else {}
    if not found or not (found["found"] or found["dropped"]):
        return ""
    count = len(found["found"]) + len(found["dropped"])
    title = (t("Candidates: {}, dropped: {}", count, len(found["dropped"])) if found["decided"]
             else t("Candidates so far, before the counter-check: {}", count))
    items = [f"- {_line(name)}" for name in found["found"]]
    items += [f"- ~~{_line(name)}~~ · {t('dropped')}" for name in found["dropped"]]
    return "\n".join([f"**{title}**", "", *_fitting(items, 30_000, t)])


def check(row: Mapping[str, Any], t: Texts, now: float, command: str) -> Check | None:
    """What a row of ``Store.checks`` looks like among the checks of the commit. ``None``: it has no place there.

    It never blocks a merge, and errors are not named, because their texts are meant for the log.
    ``command`` starts the review at once, and is empty if nothing does.

    @relation(REV-044, REV-072, REV-089, scope=function)
    """
    newer = Check("completed", "skipped", t("Replaced by a newer review"), t("Replaced by a newer review"))
    log = t("The log of the service has the reason.")
    state, post = row["state"], row["post"]
    start = f" {t('`{}` starts it at once.', command)}" if command else ""
    if state == "waiting" and row["reason"] == CONFLICT:
        return Check("queued", "", t("The review waits until the merge conflict is resolved"),
                     t("Then it starts by itself.") + start)
    if state == "waiting":
        text = t("An attempt failed. The next one starts by itself.") if waits_for_attempt(row) else (
            safe(plain(row["reason"])) or t("It starts by itself."))
        return Check("queued", "", _waits(row, t, now), text + start)
    if state in ("running", "batch"):
        title, steps = _progress(row, t)
        return Check("in_progress", "", title or t("The review is running"),
                     steps + t("The result comes into the pull request.") + start)
    if state in ("skipped", "refused"):
        return Check("completed", "skipped" if state == "skipped" else "neutral", t("No review"), safe(plain(row["reason"])))
    if state == "superseded":
        return newer
    if state == "failed":
        return Check("completed", "neutral", t("The review failed"), log)
    if row["verdict"]:
        conclusion = "neutral" if row["verdict"] == "Changes recommended" else "success"
        summary = f"{t('Open findings: {}', row['pending'])}. {t('This is only a hint, not an approval.')}"
        return Check("completed", conclusion, t(row["verdict"]), "\n\n".join(filter(None, (summary, _candidates(row, t)))))
    if post == "waiting":
        title, steps = _progress(row, t)
        return Check("in_progress", "", title or t("The review is finished and is being written"),
                     steps + t("The result comes into the pull request."))
    if post == "failed":
        return Check("completed", "neutral", t("The review could not be written"), log)
    if post in (None, "off"):  # finished after somebody has deactivated the repository
        return Check("completed", "neutral", t("No review"), t("ClawDigger does not write here any more."))
    return newer if post == "superseded" else None


def overview(data: Mapping[str, Any], found: Iterable[Entry], pull: str, t: Texts,
             writing: Iterable[Remark] = ()) -> str:
    """Text of the newest review: the result, a list of all findings, and in full those without a comment on a line.

    @relation(REV-042, scope=function)

    ``pull`` is the address of the pull request. The comments of ``writing`` have no address yet.
    """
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
             and (entry.found["path"], entry.found["line"], remark(entry, t)) not in on_lines]
    if alone:
        lines += ["", f"#### {t('Without a comment of its own')}", ""]
        lines += _fitting([f"{_code(entry.found['path'])}{f', {t('line {}', entry.found['line'])}' if entry.found['line'] else ''}\n\n{_shown(entry, t)}\n"
                           for entry in alone], MAX_BODY - 40_000, t)
    return "\n".join(lines)


def replaced(address: str, t: Texts) -> str:
    """Text of an earlier review. The newest one has the list."""
    return f"[{t('The list of findings is in the newest review.')}]({address})"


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
    name = principle(entry.found["kind"], entry.found["rule"])
    start = f"[{name}]({principle_page(name, t.german)}): " if name else ""
    return f"- {_badge(entry.found, t)} {start}{title} · {note}"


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
    name = principle(found["kind"], found["rule"])
    start = f'<b><a href="{principle_page(name, t.german)}">{name}</a>:</b> ' if name else ""
    # The title stands alone in its <b>, because _comment_of looks for it.
    title = f"{'✓ ' if fixed else ''}{_badge(found, t)} {start}<b>{_html(found['title'])}</b>"
    return _details(title, "\n\n".join(lines), unfolded=not fixed).lstrip("\n")


def _html(text: str) -> str:
    """One line for the title of a block that can be folded, where Markdown has no effect."""
    parts = re.split(r"`([^`]+)`", _short(text))
    return "".join(f"<code>{html.escape(part)}</code>" if number % 2 else _harmless(part)
                   for number, part in enumerate(parts))


# Whole repositories --------------------------------------------------------

#: Rules about security: those of this service, those of ruff, and what zizmor reports.
_SECURITY_RULE = re.compile(r"(SEC|CI)-|ERR-05|S\d|zizmor|CWE|CVE", re.IGNORECASE)
#: Words that hint at a security hole behind another rule, only as a net below the answer of the model.
_SECURITY_WORD = re.compile(
    r"vulnerab|exploit|attack|bypass|unauthori[sz]|signed[ -]in|malicious|untrusted|inject|travers|credential|password|passphrase|secret|"
    r"(api|private|access)[ _-]?(key|token)|CWE-|CVE-|\b(XSS|CSRF|SSRF|RCE)\b", re.IGNORECASE)


def confidential(found: Mapping[str, Any]) -> bool:
    """Whether a finding could be a security hole. One hint is enough, and the model cannot take one back.

    @relation(REV-053, scope=function)
    """
    # The list is public, and so is Cargo.lock wherever this matters. The model could write this name, too.
    if found["analyser"] in analysers.WITH_LIST and found.get("search") == 0:
        return False
    return found["kind"] == "defect" and bool(
        found.get("security") or found["severity"] == "critical" or found["analyser"] == "zizmor" or _SECURITY_RULE.match(found["rule"])
        or _SECURITY_WORD.search(f"{found['title']} {found['text']}"))


def whole_mark(name: str) -> str:
    return f"<!-- clawdigger:whole:{name} -->"


def whole_title(data: Mapping[str, Any], t: Texts) -> str:
    return f"ClawDigger: {t('review of the whole repository, commit {}', data['head'][:12])}"


def whole_issue(data: Mapping[str, Any], mark: str, advisories: Sequence[str], repository: str, t: Texts) -> str:
    """Text of the issue with the findings of a whole repository. ``repository`` is its address.

    Of the confidential ones it only says that they exist, not even how many. ``advisories``: where they stand,
    empty if only on the web page.

    @relation(REV-053, scope=function)
    """
    shown = [found for found in data["findings"] if not confidential(found)]
    lines = [mark]
    if len(shown) < len(data["findings"]):
        note = (t("There are also findings that could be security holes. They stand in a [private draft of a "
                  "security advisory]({}).", advisories[0]) if len(advisories) == 1 else
                t("There are also findings that could be security holes. They stand in private drafts of security "
                  "advisories: {}.", ", ".join(f"[{number}]({one})" for number, one in enumerate(advisories, 1)))
                if advisories else
                t("There are also findings that could be security holes. They only stand on the web page of ClawDigger."))
        lines += [f"> [!IMPORTANT]\n> {note}", ""]
    defects, remarks = _by_level(shown)
    lines += [f"{t('Findings')}: {len(defects)}. {t('Clean code remarks')}: {len(remarks)}. "
              + t("This is only a hint, not an approval.")]
    if data["parts"]["done"] < data["parts"]["total"]:
        lines += ["", t("Only {} of {} parts were reviewed.", data["parts"]["done"], data["parts"]["total"])]
    lines += [line for report in data["reports"] if report["tool"] in analysers.WITH_LIST and report["state"] != "ran"
              for line in ("", t("Comparison with the list of known vulnerabilities, {}: {}", report["tool"], _line(report["state"])))]
    if data["left_out"]:
        paths = ", ".join(_code(_readable(path)) for path in data["left_out"][:MAX_FILES])
        more = f", {t('{} more', len(data['left_out']) - MAX_FILES)}" if len(data["left_out"]) > MAX_FILES else ""
        lines += ["", f"{t('Not reviewed, too large')}: {paths}{more}"]
    blocks = [block for title, chosen in ((t("Findings"), defects), (t("Clean code"), remarks)) if chosen
              for block in (f"\n### {title}\n", *(_placed(found, data["head"], repository, t) for found in chosen))]
    if data.get("criteria"):
        # In front, because a long list of findings can cut off the end.
        blocks.insert(0, _criteria(data["criteria"], t))
    return _filled(lines, blocks, _footer(data, None, t), t)


MAX_SHOWN = 5  # files for one criterion
_STATE_SIGNS = {"met": "✅", "missing": "❌", "unknown": "❔"}


def _criteria(criteria: Iterable[Mapping[str, Any]], t: Texts) -> str:
    """The table with the criteria of the OpenSSF.

    @relation(REV-135, scope=function)
    """
    rows = []
    for one in criteria:
        files = ", ".join(_code(_readable(path)).replace("|", "\\|") for path in one["files"][:MAX_SHOWN])
        more = f", {t('{} more', len(one['files']) - MAX_SHOWN)}" if len(one["files"]) > MAX_SHOWN else ""
        note = " ".join(filter(None, [t(NOTES[one["note"]]) if one["note"] else "", files + more]))
        rows.append(f"| {t(NAMES[one['name']])} | {_STATE_SIGNS[one['state']]} {t(STATES[one['state']])} | {note} |")
    return "\n".join([f"\n### {t('Criteria of the OpenSSF')}\n", t("Only the files of the repository were compared. This is not the "
                      "score of the OpenSSF Scorecard."), "",
                      f"| {t('Criterion')} | {t('State')} | {t('Note')} |", "| --- | --- | --- |", *rows])


def confidential_key(found: Mapping[str, Any]) -> tuple[str, int, str]:
    """Tells whether a finding stands in an earlier draft already."""
    return found["path"], found["line"], found["title"]


def whole_advisory(data: Mapping[str, Any], mark: str, repository: str, t: Texts) -> tuple[str, str]:
    """Text and severity of the private draft with the confidential findings.

    @relation(REV-053, scope=function)
    """
    found, _ = _by_level(found for found in data["findings"] if confidential(found))
    lines = [mark, t("A language model has found this. Check each finding before you publish anything."), ""]
    return (_filled(lines, [_placed(item, data["head"], repository, t) for item in found], _footer(data, None, t), t),
            found[0]["severity"])


def _by_level(findings: Iterable[Mapping[str, Any]]) -> tuple[list[Mapping[str, Any]], list[Mapping[str, Any]]]:
    """Defects, the worst first, and the remarks about clean code."""
    findings = list(findings)
    return (sorted((found for found in findings if found["kind"] == "defect"),
                   key=lambda found: SEVERITIES.index(found["severity"])),
            [found for found in findings if found["kind"] != "defect"])


def _placed(found: Mapping[str, Any], head: str, repository: str, t: Texts) -> str:
    path = quote(found["path"].encode("utf-8", "surrogateescape"))
    place = f"{_code(_readable(found['path']))}, {t('line {}', found['line'])}"
    return f"[{place}]({repository}/blob/{head}/{path}#L{found['line']})\n\n{_folded(found, t)}\n"


def _readable(path: str) -> str:
    """A name that is not UTF-8 would make GitHub refuse the whole text."""
    return path.encode("utf-8", "surrogateescape").decode(errors="replace")


def _filled(lines: list[str], blocks: list[str], end: list[str], t: Texts) -> str:
    room = MAX_BODY - sum(len(line) + 1 for line in (*lines, *end))
    return "\n".join([*lines, *_fitting(blocks, room, t), *end])
