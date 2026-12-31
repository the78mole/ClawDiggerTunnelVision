"""Runs the static analysers on the changed files of a commit.

Every analyser gets an empty directory with only the files it checks. It sees no
configuration file of the pull request, which could silence a message. Only
messages on changed lines are kept, and errors that make a file unreadable.
"""

from __future__ import annotations

import json
import re
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from pathlib import Path, PurePosixPath

from clawdigger import emulation, rustsec, syntax
from clawdigger.snapshot import Snapshot
from clawdigger.vhdl import __file__ as VHDL_CHECK

TIMEOUT = 180
MAX_FILE = 2_000_000
#: Where the folders with the lists are, one for every tool.
LISTS = Path("/lists")
#: Rules of our own for ast-grep.
RUST_RULES = str(Path(__file__).with_name("rust.yml"))
#: Rule name of an error that makes the whole file unreadable.
SYNTAX = "syntax"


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

    @property
    def failed(self) -> bool:
        return self.state.startswith(("failed", "not installed"))


class OutputError(Exception):
    """The analyser did not deliver a readable result."""


class NotInstalledError(Exception):
    """The program of the analyser is missing."""


@dataclass(frozen=True)
class Analyser:
    name: str
    applies: Callable[[str], bool]
    command: list[str]
    parse: Callable[[str, str], Iterable[tuple[str, int, str, str]]]
    #: Exit codes of a complete run, with and without messages.
    exit_codes: tuple[int, ...] = (0, 1)
    #: The program checks only the first file of a call.
    one_by_one: bool = False
    #: Only runs if the repository has switched on these additional rules.
    pack: str = ""
    #: Another program that the command starts.
    needs: str = ""
    #: Names every line of a place. Only the first changed one becomes a message.
    every_line: bool = False
    #: Folder with the list that it compares with, see ``lists``. ``run`` leaves it out, see ``vulnerabilities``.
    list_name: str = ""


def _suffix(*endings: str) -> Callable[[str], bool]:
    return lambda path: PurePosixPath(path).suffix.lower() in endings


def _workflow(path: str) -> bool:
    return path.startswith(".github/workflows/") and path.endswith((".yml", ".yaml"))


def _dockerfile(path: str) -> bool:
    name = PurePosixPath(path).name.lower()
    return name == "dockerfile" or name.startswith("dockerfile.") or name.endswith(".dockerfile")


_WEB = (".html", ".htm", ".css")
_ZSH_NAMES = (".zshrc", ".zshenv", ".zprofile", ".zlogin", ".zlogout")
_SHEBANG = re.compile(rb"#![^\n]*?\b(zsh|bash|dash|ksh|sh)\b")


def _zsh(path: str) -> bool:
    return path.endswith((".zsh", *(f"/{name}" for name in _ZSH_NAMES))) or path in _ZSH_NAMES


def _data(path: str) -> bool:
    # actionlint reports syntax errors in workflows.
    return PurePosixPath(path).suffix.lower() in syntax.CHECKS and not _workflow(path)


def _kind(snapshot: Snapshot, path: str) -> str:
    """The path, with the ending that fits the first line of a shell script."""
    if (PurePosixPath(path).suffix.lower() in ("", ".sh", ".bash")
            and (match := _SHEBANG.match(snapshot.content(path)[:200]))):
        return path + (".zsh" if match[1] == b"zsh" else ".sh")
    return path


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


_IN_SCRIPT = re.compile(r"shellcheck reported issue in this script: (SC\d+):(\w+):(\d+):\d+: (.*)", re.DOTALL)
_LITERAL_BLOCK = re.compile(r"\brun:\s*\|[-+\d]*\s*(?:#.*)?$")


def _actionlint(out: str, _err: str):
    for item in _json(out) or []:
        line, rule, text = item["line"], item["kind"], item["message"]
        if rule == "runner-label":  # New labels and those of own runners are unknown to actionlint.
            continue
        if match := _IN_SCRIPT.match(text):
            rule, level, row, text = match.groups()
            if level not in ("error", "warning"):
                continue
            # The line is that of "run:", the row counts inside the script.
            if _LITERAL_BLOCK.search(item.get("snippet", "").split("\n")[0]):
                line += int(row)
        yield item["filepath"], line, rule, text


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


def _biome(out: str, _err: str):
    for item in _json(out)["diagnostics"]:
        rule = item["category"]
        place = item["location"]
        yield place["path"], place["start"]["line"], SYNTAX if rule == "parse" else rule, item["message"]


def _syntax(out: str, _err: str):
    for line in out.splitlines():
        item = _json(line)
        yield item["file"], item["line"], SYNTAX, item["text"]


def _packages(out: str, _err: str):
    for line in out.splitlines():
        item = _json(line)
        yield item["file"], item["line"], item["id"], line


def _emulation(out: str, _err: str):
    for line in out.splitlines():
        item = _json(line)
        yield item["file"], item["line"], item["rule"], item["text"]


_ZSH_ERROR = re.compile(r"^(?P<file>\./.+?):(?P<line>\d+): (?P<text>.*)$")


def _zsh_errors(_out: str, err: str):
    for line in err.splitlines():
        if match := _ZSH_ERROR.match(line):
            yield match["file"], int(match["line"]), SYNTAX, match["text"]


def _ast_grep(out: str, _err: str):
    # The program gives its matches in another order every time.
    for item in sorted(_json(out), key=lambda item: (item["file"], item["range"]["start"]["line"], item["ruleId"])):
        first, last = (item["range"][end]["line"] + 1 for end in ("start", "end"))
        place = f" (lines {first} to {last})" if last > first else ""
        for line in range(first, last + 1):
            yield item["file"], line, item["ruleId"], item["message"] + place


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
             ["actionlint", "-pyflakes=", "-format", "{{json .}}"], _actionlint),
    Analyser("ghdl", _suffix(".vhd", ".vhdl"), [sys.executable, "-I", VHDL_CHECK], _syntax, (0,),
             pack="vhdl", needs="ghdl"),
    Analyser("hadolint", _dockerfile, ["hadolint", "--no-fail", "--disable-ignore-pragma", "--format=json"], _hadolint),
    Analyser("oxlint", _suffix(".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte", ".astro"),
             ["oxlint", "-c", "{config}/oxlint.json", "--format=json"], _oxlint),
    Analyser("cppcheck", _suffix(".c"), [*_CPPCHECK_CALL, "--language=c"], _cppcheck, (0,)),
    # Headers are read as C++, because C++ in a header read as C is a syntax error.
    Analyser("cppcheck", _suffix(".cc", ".cpp", ".cxx", ".h", ".hpp"),
             [*_CPPCHECK_CALL, "--language=c++"], _cppcheck, (0,)),
    # The program of an Arduino sketch is C++ without the lines that the build adds.
    Analyser("cppcheck", _suffix(".ino"), [*_CPPCHECK_CALL, "--language=c++"], _cppcheck, (0,), pack="arduino"),
    # @relation(REV-077, scope=line)
    # Clippy would have to compile the dependencies, which executes their code.
    Analyser("ast-grep", _suffix(".rs"), ["ast-grep", "scan", f"--rule={RUST_RULES}", "--no-ignore=hidden",
                                          "--no-ignore=dot", "--no-ignore=vcs", "--json=compact"], _ast_grep, (0,), every_line=True),
    # Also checks the scripts and styles inside HTML.
    Analyser("biome", _suffix(*_WEB),
             ["biome", "lint", "--config-path={config}", "--reporter=json", "--max-diagnostics=none"], _biome),
    Analyser("syntax", _data, [sys.executable, "-I", syntax.__file__], _syntax, (0,)),
    # "-n" reads the script without running it, "-f" leaves out the start files.
    Analyser("zsh", _zsh, ["zsh", "-f", "-n"], _zsh_errors, one_by_one=True),
    Analyser("emulation", _workflow, [sys.executable, "-I", emulation.__file__], _emulation, (0,)),
    Analyser("RustSec", lambda path: PurePosixPath(path).name == "Cargo.lock",
             [sys.executable, "-I", rustsec.__file__, "{list}"], _packages, (0,), list_name="rustsec"),
]

#: Names of the analysers that compare with a list. Everybody can read these lists.
WITH_LIST = frozenset(analyser.name for analyser in ANALYSERS if analyser.list_name)

_CONFIG = {
    "oxlint.json": {"categories": {"correctness": "warn", "suspicious": "warn"}},
    "biome.json": {
        "files": {"maxSize": MAX_FILE},
        "css": {"parser": {"tailwindDirectives": True}},
        "linter": {"rules": {
            "recommended": False, "suspicious": {"recommended": True},
            # A script in a page can be used by other scripts and by "onclick".
            "correctness": {"recommended": True, "noUnusedVariables": "off",
                            "noUnusedFunctionParameters": "off", "noUnusedImports": "off"},
        }},
    },
}


#: Path, line, rule and text of a message.
Row = tuple[str, int, str, str]
#: Runs one analyser over files. Raises ``OutputError`` or ``NotInstalledError``.
Check = Callable[[Analyser, dict[str, bytes]], list[Row]]


def run(snapshot: Snapshot, analysers: list[Analyser] | None = None, check: Check | None = None,
        packs: tuple[str, ...] = ()) -> list[Report]:
    """Runs every analyser that fits a changed file and the additional rules in ``packs``."""
    files = [
        path for path in snapshot.changed_files
        if snapshot.tree[path].regular and snapshot.tree[path].size <= MAX_FILE
    ]
    kinds = {path: _kind(snapshot, path) for path in files}
    reports = []
    for analyser in ANALYSERS if analysers is None else analysers:
        if analyser.list_name or analyser.pack and analyser.pack not in packs:
            continue
        if chosen := [path for path in files if analyser.applies(kinds[path])]:
            reports.append(_report(analyser, chosen, snapshot, check or check_here))
    return reports


# These analysers have no option to ignore comments that switch off rules. The
# pull request must not decide what is reported about it.
_DIRECTIVE = re.compile(rb"shellcheck(?=[ \t][^\n]*\bdisable=)|(?:oxlint|eslint)(?=-disable)|(?:biome|ast-grep)(?=-ignore)")


def _disarm(match: re.Match[bytes]) -> bytes:
    return b"x" * len(match[0])


def _write(files: dict[str, bytes], root: Path) -> None:
    root.mkdir(parents=True)
    for path, content in files.items():
        target = root / path
        if not target.is_relative_to(root) or ".." in target.parts:
            raise OutputError(f"unsafe path: {path}")
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(_DIRECTIVE.sub(_disarm, content))


def _report(analyser: Analyser, paths: list[str], snapshot: Snapshot, check: Check) -> Report:
    report = Report(analyser.name, len(paths))
    head = {path: snapshot.content(path) for path in paths}
    try:
        found = check(analyser, head)
        unreadable = {path for path, line, rule, _text in found
                      if rule == SYNTAX and line not in snapshot.changed_lines.get(path, ())}
        # The files that had a syntax error already before the change.
        before = {path: content for path in sorted(unreadable)
                  if (content := snapshot.base_content(path)) is not None}
        broken_before = {row[0] for row in check(analyser, before) if row[2] == SYNTAX} if before else set()
    except NotInstalledError:
        report.state = "not installed"
        return report
    except OutputError as error:
        report.state = f"failed: {error}"
        return report
    seen, with_error, places = set(), set(), set()
    for path, line, rule, text in found:
        if rule == SYNTAX:
            # One missing character often gives many errors. Templates are only
            # readable after they are filled in.
            if path in broken_before or path in with_error or syntax.template(head.get(path, b"")):
                continue
            with_error.add(path)
        elif line not in snapshot.changed_lines.get(path, ()):
            continue
        elif analyser.every_line and " (lines " in text:
            if (path, rule, text) in places:
                continue
            places.add((path, rule, text))
        message = Message(analyser.name, path, line, rule, text)
        if message not in seen:
            seen.add(message)
            report.messages.append(message)
    return report


def check_here(analyser: Analyser, files: dict[str, bytes], lists: Path | None = None) -> list[Row]:
    """Runs one analyser on this computer. The messages have the paths of the repository."""
    program = shutil.which(analyser.command[0])
    if program is None or (analyser.needs and shutil.which(analyser.needs) is None):
        raise NotInstalledError(analyser.name)
    found: list[Row] = []
    with tempfile.TemporaryDirectory(prefix="clawdigger-") as name:
        source, config = Path(name, "source"), Path(name, "config")
        _write(files, source)
        config.mkdir()
        for file, content in _CONFIG.items():
            (config / file).write_text(json.dumps(content), encoding="utf-8")
        options = [part.replace("{config}", str(config)).replace("{list}", str((lists or LISTS) / analyser.list_name / "list")) for part in analyser.command[1:]]
        # "./" keeps a file named like an option from being read as one.
        names = [f"./{path}" for path in files]
        for chosen in [[name] for name in names] if analyser.one_by_one else [names]:
            try:
                result = subprocess.run([program, *options, *chosen], cwd=source, capture_output=True, text=True,
                                        errors="surrogateescape", check=False, timeout=TIMEOUT)
            except subprocess.TimeoutExpired as error:
                raise OutputError(f"stopped after {TIMEOUT} s") from error
            if result.returncode not in analyser.exit_codes:
                raise OutputError(f"exit code {result.returncode}: {result.stderr.strip()[:300]}")
            try:
                found += [(_relative(file, source), int(line), rule, text)
                          for file, line, rule, text in analyser.parse(result.stdout, result.stderr)]
            except (KeyError, TypeError, IndexError) as error:
                raise OutputError(f"unexpected output: {type(error).__name__} {error}") from error
    return found


def _relative(file: str, source: Path) -> str:
    path = Path(file)
    if path.is_absolute():
        for root in (source, source.resolve()):
            if path.is_relative_to(root):
                return path.relative_to(root).as_posix()
    return PurePosixPath(file).as_posix().removeprefix("./")
