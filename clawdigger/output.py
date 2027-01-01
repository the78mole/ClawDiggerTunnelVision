"""Shows a review as text or as data. Nothing here publishes anything."""

from __future__ import annotations

import json
from dataclasses import asdict
from pathlib import Path
from typing import Any

from clawdigger.review import Review
from clawdigger.settings import principle

_VERDICT = {"clear": "No blocking finding", "open": "Blocking findings are open"}


def markdown(review: Review) -> str:
    usage = review.usage
    lines = [
        "# Review", "",
        f"**{_VERDICT[review.verdict]}**", "",
        (f"Commit `{review.head[:12]}`, {review.reviewed_lines} reviewed lines, model `{review.model}`, "
        f"{f'only the part since `{review.since[:12]}`, ' if review.since else ''}"
        f"{review.cost:.2f} $, {usage.input + usage.cache_write + usage.cache_read} input tokens "
        f"({usage.cache_read} of them from the cache), {usage.output} output tokens, {usage.calls} calls"),
        "", "## Static analysers", "",
        "| Analyser | Files | State | Messages |", "| --- | --- | --- | --- |",
        *(f"| {r.tool} | {r.files} | {r.state} | {len(r.messages)} |" for r in review.reports),
    ]
    for title, kind in (("Findings", "defect"), ("Clean code", "clean_code")):
        lines += ["", f"## {title}", ""]
        chosen = [finding for finding in review.findings if finding.kind == kind]
        for finding in chosen:
            name = principle(kind, finding.rule)
            level = (f"{name}: " if name else "") if kind == "clean_code" else f"[{finding.severity}] "
            rule = f" ({finding.rule})" if finding.rule else ""
            if finding.origin:
                rule += f", stands since job {finding.origin['job']}"
            if finding.search == 0:
                lines += [f"### {level}{finding.title}", "", f"`{finding.path}:{finding.line}`{rule}", "",
                          "Found by a fixed check, without the model.", "",
                          *([finding.text, ""] if finding.text != finding.title else [])]
                continue
            source = f"\n\nFirst reported by {finding.analyser}." if finding.analyser else ""
            if finding.search == 2:
                source += "\n\nFound by the second search."
            lines += [f"### {level}{finding.title}", "",
                      f"`{finding.path}:{finding.line}`{rule}", "", finding.text + source, ""]
        if not chosen:
            lines.append("None.")
    if review.fixed:
        lines += ["", "## Fixed since the earlier review", ""]
        lines += [f"- `{f.finding.path}:{f.finding.line}` {f.finding.title}" + (f": {f.reason}" if f.reason else "")
                  for f in review.fixed]
    if review.requirements:
        lines += ["", "## Requirements", "", "```text", *review.requirements, "```"]
    if review.dropped:
        lines += ["", "## Left out", ""]
        lines += [f"- `{d.finding.path}:{d.finding.line}` {d.finding.title}: {d.reason}"
                  for d in review.dropped]
    return "\n".join(lines) + "\n"


def data(review: Review) -> dict[str, Any]:
    return asdict(review) | {"verdict": review.verdict}


def write(review: Review, folder: Path) -> None:
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "review.md").write_text(markdown(review), encoding="utf-8", errors="backslashreplace")
    (folder / "review.json").write_text(json.dumps(data(review), indent=1), encoding="utf-8")
