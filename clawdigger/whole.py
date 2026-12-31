"""Review of a whole repository, part by part.

A repository does not fit into one conversation with the model. So every part holds some files, which
the model reads as a whole, and it can look up everything else.

@relation(REV-052, PROP-017, scope=file)
"""

from __future__ import annotations

from collections.abc import Iterable, Sequence
from dataclasses import dataclass, replace
from typing import Any

from clawdigger import analysers, kicad, output, review
from clawdigger.provider import Usage
from clawdigger.review import Dropped, Finding, Review
from clawdigger.settings import DATA, ReviewSettings
from clawdigger.snapshot import Snapshot
from clawdigger.texts import Texts
from clawdigger.vulnerabilities import Vulnerabilities

#: Title of the job.
TITLE = "Whole repository"

#: Largest part. One file can be larger, up to MAX_FILE.
PART_LINES = 2000
PART_BYTES = 120_000
PART_FILES = 100
#: Bytes from which a file is left out, because it would fill the conversation.
MAX_FILE = 400_000
#: Files that nobody reads as text, besides data and generated ones.
DRAWINGS = ("**/*.svg",)


@dataclass(frozen=True)
class Part:
    files: tuple[str, ...]
    lines: int


def snapshot(repo: Any, head: str, settings: ReviewSettings, files: Sequence[str] = ()) -> Snapshot:
    return Snapshot.whole(repo, head, (*settings.ignore, *DATA, *DRAWINGS), tuple(files))


def _size(shown: Snapshot, path: str, count: int, settings: ReviewSettings) -> tuple[int, int]:
    """Lines and bytes that the model gets of a file, which are few for a board that is described in words.

    @relation(REV-061, scope=function)
    """
    if "kicad" in settings.rules and kicad.is_described(path):
        described = review.readable(replace(shown, only=(path,)), settings).lines
        if described:
            return len(described), sum(len(line.encode()) + 1 for line in described)
    return count, shown.tree[path].size


def split(shown: Snapshot, settings: ReviewSettings) -> tuple[list[Part], list[str]]:
    """The parts, and the files that are too large. Neighbours in the tree stay together."""
    parts: list[Part] = []
    files: list[str] = []
    left_out: list[str] = []
    lines = size = 0
    for path, count in shown.line_counts().items():
        entry = shown.tree[path]
        if not entry.regular or not count:
            continue
        count, length = _size(shown, path, count, settings)
        if length > MAX_FILE:
            left_out.append(path)
            continue
        if files and (lines + count > PART_LINES or size + length > PART_BYTES or len(files) == PART_FILES):
            parts.append(Part(tuple(files), lines))
            files, lines, size = [], 0, 0
        files.append(path)
        lines, size = lines + count, size + length
    if files:
        parts.append(Part(tuple(files), lines))
    return parts, left_out


def combine(done: Iterable[dict[str, Any]], shown: Snapshot, settings: ReviewSettings, texts: Texts,
            vulnerabilities: Vulnerabilities | None = None) -> Review:
    """One review from the data of the finished parts. The requirements and the packages are checked here, once for all."""
    parts = list(done)
    result = Review(parts[0]["model"], shown.base, shown.head, 0, [])
    reports: dict[str, analysers.Report] = {}
    seen: dict[tuple[str, str, int, str], tuple[int, int]] = {}  # number of the part and place in the result
    for number, data in enumerate(parts):
        result.reviewed_lines += data["reviewed_lines"]
        result.cost += data["cost"]
        result.usage.add(Usage(**data["usage"]))
        for item in data["reports"]:
            report = reports.setdefault(item["tool"], analysers.Report(item["tool"], 0))
            report.files += item["files"]
            report.messages += [analysers.Message(**message) for message in item["messages"]]
            if item["state"] != "ran":
                report.state = item["state"]
        for item in data["findings"]:
            finding = Finding.stored(item)
            # A defect between two files can be found from both sides, that is in two parts.
            first, place = seen.setdefault((finding.kind, finding.path, finding.line, finding.rule),
                                           (number, len(result.findings)))
            if first == number:
                result.findings.append(finding)
            else:
                kept = result.findings[place]
                result.findings[place] = replace(kept, security=kept.security or finding.security)
                result.dropped.append(Dropped(finding, "another part has already reported this place"))
        result.dropped += [Dropped(Finding.stored(item["finding"]), item["reason"]) for item in data["dropped"]]
    result.reports = list(reports.values())
    review.add_facts(shown, settings, texts, result, vulnerabilities)
    return result


def data(result: Review, done: int, total: int, left_out: list[str], ended: str) -> dict[str, Any]:
    """``ended`` is why not all parts were reviewed."""
    return output.data(result) | {"parts": {"done": done, "total": total}, "left_out": left_out, "ended": ended}

