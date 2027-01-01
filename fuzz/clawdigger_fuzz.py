"""Atheris fuzzer for the parsers in ClawDigger that read text from strangers.

One target per call, the input is an arbitrary byte stream:

    python fuzz/clawdigger_fuzz.py kicad -max_total_time=60 fuzz/corpus/kicad

Each target allows only the error that its caller handles. Any other exception ends the run, and
libFuzzer writes the input as ``crash-*``. ``.github/workflows/fuzz.yml`` runs all targets.

@relation(DEL-007, REV-017, scope=file)
"""

from __future__ import annotations

import re
import sys
from pathlib import Path
from types import SimpleNamespace

import atheris

with atheris.instrument_imports(include=["clawdigger"]):
    from clawdigger import (
        commands,
        emulation,
        kicad,
        openssf,
        publish,
        requirements,
        scopes,
        settings,
        syntax,
        usages,
    )
    from clawdigger.snapshot import split_lines

SETTINGS = settings.Settings(app_id=1, private_key_file=Path("key.pem"), repositories=("owner/name",))
#: Between the state before and after the change.
BORDER = b"\n=====\n"


def fuzz_kicad(data: bytes) -> None:
    """Schematics and boards, two states of one file."""
    new, _, old = data.partition(BORDER)
    path = "a.kicad_pcb" if b"kicad_pcb" in new[:20] else "a.kicad_sch"
    try:
        lines = kicad._describe(path, old or None, new, path)
    except kicad.KicadError:
        return
    if not lines:
        raise AssertionError("no description")


def fuzz_requirements(data: bytes) -> None:
    """StrictDoc documents."""
    nodes, _problems = requirements.read("a.sdoc", data)
    for node in nodes:
        if not node.line <= node.last_line <= data.count(b"\n") + 1:
            raise AssertionError(f"lines {node.line} to {node.last_line}")


class Files:
    """The part of a ``Snapshot`` that the readers of code need, without git. All lines are changed."""

    def __init__(self, files: dict[str, bytes], removed: bytes) -> None:
        self.tree = {path: SimpleNamespace(regular=True, size=len(data)) for path, data in files.items()}
        self.removed_lines = split_lines(removed)
        # The second file is not part of the change, so names can be used there.
        self.changed_lines = {path: set(range(1, len(split_lines(data)) + 1)) for path, data in list(files.items())[:1]}
        self._files = files

    def content(self, path: str) -> bytes:
        return self._files[path]

    def contents(self, paths: list[str]) -> dict[str, bytes]:
        return {path: self._files[path] for path in paths}

    def word(self, name: str) -> list[tuple[str, int, str]]:
        return [(path, number, line) for path, data in self._files.items()
                for number, line in enumerate(split_lines(data), 1) if name in line]


def fuzz_code(data: bytes) -> None:
    """Names and ``@relation`` markers in code, and the tree of requirements: code, document, removed lines."""
    code, _, rest = data.partition(BORDER)
    document, _, removed = rest.partition(BORDER)
    files = Files({"a.py": code, "b.sdoc": document}, removed)
    usages.text(usages.find(files))
    tree = requirements.Tree(files, SimpleNamespace(of=lambda path: "", chosen=lambda path: True))
    for problem in tree.problems():
        if problem.line < 1:
            raise AssertionError(f"line {problem.line}")
    scopes.measure("a.py", code)
    for place in scopes.places(tree.markers):
        if place.lines < 0:
            raise AssertionError(f"block of {place.lines} lines")
    tree.elsewhere  # noqa: B018, only computed when it is read


def fuzz_settings(data: bytes) -> None:
    """``.clawdigger.yml`` and the settings of the installation."""
    text = data.decode("utf-8", "replace")
    for read in (lambda: settings.for_repository(SETTINGS, text), lambda: settings.installation(text)):
        try:
            read()
        except settings.SettingsError:
            pass


def fuzz_workflow(data: bytes) -> None:
    """The programs that read data files and workflows."""
    for name in ("a.json", "a.yml", "a.xml"):
        if (error := syntax.check(name, data)) and error[0] < 1:
            raise AssertionError(f"line {error[0]}")
    emulation.check(data)
    openssf.commands(data)


def fuzz_comment(data: bytes) -> None:
    """Commands in comments, and texts that the service writes to GitHub."""
    text = data.decode("utf-8", "replace")
    command = commands.parse(text, "clawdigger")
    if command and commands.parse(f"@clawdigger {command}", "clawdigger") != command:
        raise AssertionError(f"{command} is read differently the second time")
    # Code keeps its signs, so this only holds without it. "&#91;" is a sign without effect.
    if "`" not in text and re.search(r"[<>\[\]\\]|@\w|(?<!&)#\w", publish.safe(text)):
        raise AssertionError("a sign with an effect on GitHub")


TARGETS = {"kicad": fuzz_kicad, "requirements": fuzz_requirements, "settings": fuzz_settings,
           "code": fuzz_code, "workflow": fuzz_workflow, "comment": fuzz_comment}


def main() -> None:
    if len(sys.argv) < 2 or sys.argv[1] not in TARGETS:
        sys.exit(f"Missing target: {' | '.join(TARGETS)}")
    target = TARGETS[sys.argv.pop(1)]
    atheris.Setup(sys.argv, target)
    atheris.Fuzz()


if __name__ == "__main__":
    main()
