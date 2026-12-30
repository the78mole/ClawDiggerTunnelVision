"""Runs the static analysers on the changed files of a commit.

The files are written to an empty directory. Configuration files of the pull
request are not written, so that they cannot silence a message. Only messages
on changed lines are kept.
"""

from __future__ import annotations

import json
import re
import shutil
import subprocess
import tempfile
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from pathlib import Path, PurePosixPath

from clawdigger.snapshot import Snapshot

TIMEOUT = 180
MAX_FILE = 2_000_000


@dataclass(frozen=True)
class Message:
    tool: str
    path: str
    line: int
    rule: str
    text: str


@dataclass
class Report:
    """What one analyser did."""

    tool: str
    files: int
    state: str = "ran"
    messages: list[Message] = field(default_factory=list)


class OutputError(Exception):
    """The analyser did not deliver a readable result."""


@dataclass(frozen=True)
class Analyser:
    name: str
    applies: Callable[[str], bool]
    command: list[str]
    parse: Callable[[str, str], Iterable[tuple[str, int, str, str]]]
    #: Exit codes of a complete run, with and without messages.
    exit_codes: tuple[int, ...] = (0, 1)


def _suffix(*endings: str) -> Callable[[str], bool]:
    return lambda path: PurePosixPath(path).suffix.lower() in endings


def _workflow(path: str) -> bool:
    return path.startswith(".github/workflows/") and path.endswith((".yml", ".yaml"))


def _dockerfile(path: str) -> bool:
    name = PurePosixPath(path).name.lower()
    return name == "dockerfile" or name.startswith("dockerfile.") or name.endswith(".dockerfile")


def _json(text: str) -> object:
    try:
        return json.loads(text)
    except ValueError as error:
        raise OutputError(f"unreadable output: {error}") from error


def _ruff(out: str, _err: str):
    for item in _json(out):
        yield item["filename"], item["location"]["row"], item["code"] or "syntax", item["message"]


def _shellcheck(out: str, _err: str):
    for item in _json(out)["comments"]:
        yield item["file"], item["line"], f"SC{item['code']}", item["message"]


def _hadolint(out: str, _err: str):
    for item in _json(out):
        yield item["file"], item["line"], item["code"], item["message"]


def _actionlint(out: str, _err: str):
    for item in _json(out) or []:
        yield item["filepath"], item["line"], item["kind"], item["message"]


def _zizmor(out: str, _err: str):
    for item in _json(out):
        for location in item["locations"]:
            if location["symbolic"].get("kind") != "Primary":
                continue
            path = location["symbolic"]["key"]["Local"]["verbatim_path"]
            place = location["concrete"]["location"]
            for row in range(place["start_point"]["row"], place["end_point"]["row"] + 1):
                yield path, row + 1, item["ident"], item["desc"]


def _oxlint(out: str, _err: str):
    for item in _json(out)["diagnostics"]:
        for label in item["labels"][:1]:
            yield item["filename"], label["span"]["line"], item.get("code", ""), item["message"]


_CPPCHECK = re.compile(r"^(?P<file>.+?)\t(?P<line>\d+)\t(?P<id>\S+)\t(?P<text>.*)$")


def _cppcheck(_out: str, err: str):
    for line in err.splitlines():
        if match := _CPPCHECK.match(line):
            yield match["file"], int(match["line"]), match["id"], match["text"]


_CPPCHECK_CALL = [
    "cppcheck", "--enable=warning,portability", "--inconclusive", "--quiet",
    "--suppress=missingInclude", "--template={file}\t{line}\t{id}\t{message}",
]

ANALYSERS = [
    Analyser("ruff", _suffix(".py", ".pyi"),
             ["ruff", "check", "--isolated", "--no-cache", "--output-format=json",
              "--ignore-noqa", "--select=F,B,E9,PLE,PLW,S,ASYNC,DTZ,RUF006", "--ignore=S101"],
             _ruff),
    Analyser("shellcheck", _suffix(".sh", ".bash"), ["shellcheck", "--norc", "--format=json1"],
             _shellcheck),
    Analyser("zizmor", _workflow,
             ["zizmor", "--offline", "--no-config", "--no-ignores", "--no-exit-codes", "--format=json"], _zizmor),
    Analyser("actionlint", _workflow,
             ["actionlint", "-shellcheck=", "-pyflakes=", "-format", "{{json .}}"], _actionlint),
    Analyser("hadolint", _dockerfile, ["hadolint", "--no-fail", "--disable-ignore-pragma", "--format=json"], _hadolint),
    Analyser("oxlint", _suffix(".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"),
             ["oxlint", "-c", "{config}/oxlint.json", "--format=json"], _oxlint),
    Analyser("cppcheck", _suffix(".c"), [*_CPPCHECK_CALL, "--language=c"], _cppcheck, (0,)),
    # Headers are read as C++, because C++ in a header read as C is a syntax error.
    Analyser("cppcheck", _suffix(".cc", ".cpp", ".cxx", ".h", ".hpp"),
             [*_CPPCHECK_CALL, "--language=c++"], _cppcheck, (0,)),
]


def run(snapshot: Snapshot, analysers: list[Analyser] = ANALYSERS) -> list[Report]:
    """Runs every analyser that fits a changed file."""
    files = [
        path for path in snapshot.changed_files
        if snapshot.tree[path].regular and snapshot.tree[path].size <= MAX_FILE
    ]
    reports = []
    with tempfile.TemporaryDirectory(prefix="clawdigger-") as name:
        source, config = Path(name, "source"), Path(name, "config")
        source.mkdir()
        config.mkdir()
        (config / "oxlint.json").write_text(
            '{"categories": {"correctness": "warn", "suspicious": "warn"}}', encoding="utf-8")
        for analyser in analysers:
            chosen = [path for path in files if analyser.applies(path)]
            if chosen:
                _write(snapshot, chosen, source)
                reports.append(_run_one(analyser, chosen, snapshot, source, config))
    return reports


# These analysers have no option to ignore comments that switch off rules. The
# pull request must not decide what is reported about it.
_DIRECTIVE = re.compile(rb"shellcheck(?=[ \t][^\n]*\bdisable=)|(?:oxlint|eslint)(?=-disable)")


def _disarm(match: re.Match[bytes]) -> bytes:
    return b"x" * len(match[0])


def _write(snapshot: Snapshot, paths: list[str], root: Path) -> None:
    for path in paths:
        target = root / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(_DIRECTIVE.sub(_disarm, snapshot.content(path)))


def _run_one(
    analyser: Analyser, paths: list[str], snapshot: Snapshot, source: Path, config: Path
) -> Report:
    report = Report(analyser.name, len(paths))
    program = shutil.which(analyser.command[0])
    if program is None:
        report.state = "not installed"
        return report
    options = [part.replace("{config}", str(config)) for part in analyser.command[1:]]
    # "./" keeps a file named like an option from being read as one.
    command = [program, *options, *(f"./{path}" for path in paths)]
    try:
        result = subprocess.run(command, cwd=source, capture_output=True, text=True,
                                errors="surrogateescape", check=False, timeout=TIMEOUT)
        if result.returncode not in analyser.exit_codes:
            raise OutputError(f"exit code {result.returncode}: {result.stderr.strip()[:300]}")
        found = list(analyser.parse(result.stdout, result.stderr))
    except subprocess.TimeoutExpired:
        report.state = f"stopped after {TIMEOUT} s"
        return report
    except (OutputError, KeyError, TypeError) as error:
        report.state = f"failed: {error}"
        return report
    seen = set()
    for file, line, rule, text in found:
        path = _relative(file, source)
        message = Message(analyser.name, path, line, rule, text)
        if line in snapshot.changed_lines.get(path, ()) and message not in seen:
            seen.add(message)
            report.messages.append(message)
    return report


def _relative(file: str, source: Path) -> str:
    path = Path(file)
    if path.is_absolute():
        for root in (source, source.resolve()):
            if path.is_relative_to(root):
                return path.relative_to(root).as_posix()
    return PurePosixPath(file).as_posix().removeprefix("./")
