"""Finds jobs in GitHub workflows that build or test for arm64 on an x86 runner through emulation.

GitHub offers runners with arm64, on which the same work takes a fraction of the time.
Runs as a program of its own, like ``syntax.py``: ``python -I emulation.py FILE...`` prints one
JSON object per place. Only what the file says for sure is reported: a runner of unknown kind,
a call of another workflow and compiling for arm64 without emulation give no message.

@relation(REV-070, scope=file)
"""

from __future__ import annotations

import itertools
import json
import re
import sys
from collections.abc import Iterator
from pathlib import Path

import yaml

RULE = "emulated-arm64"
MAX_ROWS = 256  # as many jobs as GitHub starts from one matrix

# The runners of GitHub with Linux on x86. Everything else can be a runner of the user, and only Linux emulates here.
_X86 = re.compile(r"ubuntu-(?:latest|slim|\d[\w.]*)")
_CONDITION = re.compile(r"(?:matrix\.([\w.-]+)|(runner\.(?:arch|os)))\s*([!=]=)\s*'([^']*)'")
_ARM = re.compile(r"\b(?:arm64|aarch64)\b")
_MATRIX = re.compile(r"\$\{\{\s*matrix\.([\w.-]+)\s*\}\}")
_VARIABLE = re.compile(r"\$\{\{\s*env\.(\w+)\s*\}\}|\$\{(\w+)\}|\$(\w+)")
_COMMENT = re.compile(r"(?m)^[ \t]*#.*$")
_QEMU = re.compile(r"tonistiigi/binfmt|multiarch/qemu-user-static|\bqemu-user(?:-static|-binfmt)?\b")
_DOCKER = re.compile(r"--platform[= ]\s*[\"']?[\w/,]*linux/(?:arm64|aarch64)\b")
# "cross build" only compiles. The other commands start the program, which needs QEMU.
_CROSS = re.compile(r"\bcross\s+(?:\+\S+\s+)?(?:test|run|bench)\b(?:[^\\\n;&|]|\\.|\\\n)*?--target[= ]\s*[\"']?aarch64-\S*linux")


def _pairs(node: yaml.Node | None) -> list[tuple[str, yaml.Node]]:
    """Names and values of a mapping. In YAML a name can also be a list or a mapping. GitHub knows no such names."""
    pairs = node.value if isinstance(node, yaml.MappingNode) else ()
    return [(name.value, value) for name, value in pairs if isinstance(name, yaml.ScalarNode)]


def _get(node: yaml.Node | None, *keys: str) -> yaml.Node | None:
    for key in keys:
        node = next((value for name, value in _pairs(node) if name == key), None)
    return node


def _items(node: yaml.Node | None) -> list[yaml.Node]:
    return node.value if isinstance(node, yaml.SequenceNode) else [] if node is None else [node]


def _text(node: yaml.Node | None, row: dict[str, str]) -> str:
    """The text of a value, with the values of the matrix filled in. Lists give one element per line."""
    words = [item.value for item in _items(node) if isinstance(item, yaml.ScalarNode)]
    return _MATRIX.sub(lambda match: row.get(match[1], match[0]), "\n".join(words))


def _flat(name: str, node: yaml.Node) -> dict[str, str]:
    """``matrix.a.b`` for a value that is a mapping."""
    if isinstance(node, yaml.MappingNode):
        return {key: text for child, value in _pairs(node) for key, text in _flat(f"{name}.{child}", value).items()}
    return {name: _text(node, {})}


def _entry(node: yaml.Node) -> dict[str, str]:
    return {key: text for name, value in _pairs(node) for key, text in _flat(name, value).items()}


def _rows(matrix: yaml.Node | None) -> list[dict[str, str]]:
    """The values of every job of a matrix. An expression in place of a list leaves its name open."""
    if not isinstance(matrix, yaml.MappingNode):
        return [{}]
    lists = [[_flat(name, item) for item in value.value] for name, value in _pairs(matrix)
             if name not in ("include", "exclude") and isinstance(value, yaml.SequenceNode)]
    rows = [{key: text for part in parts for key, text in part.items()}
            for parts in itertools.islice(itertools.product(*lists), MAX_ROWS)] if lists else []
    excluded = [_entry(item) for item in _items(_get(matrix, "exclude"))]
    rows = [row for row in rows if not any(entry and entry.items() <= row.items() for entry in excluded)]
    original = [dict(row) for row in rows]
    for item in _items(_get(matrix, "include"))[:MAX_ROWS]:
        entry = _entry(item)
        # GitHub adds an entry to every job whose own values it does not change, else it is a job of its own.
        fitting = [row for row, first in zip(rows, original, strict=False)
                   if all(first.get(key, text) == text for key, text in entry.items())]
        for row in fitting:
            row.update(entry)
        if not fitting:
            rows.append(entry)
    return rows or [{}]


def _x86(job: yaml.Node, row: dict[str, str]) -> bool:
    runner = _get(job, "runs-on")
    if isinstance(runner, yaml.MappingNode):
        return False  # a group of runners
    return _X86.fullmatch(_text(runner, row).strip()) is not None


def _filled(text: str, step: yaml.Node, around: list[yaml.Node], row: dict[str, str]) -> str:
    """The text with the variables that the workflow sets."""
    env: dict[str, str] = {}
    for place in (*reversed(around), step):  # the nearest one wins
        for name, value in _pairs(_get(place, "env")):
            env[name] = _text(value, row)
    return _VARIABLE.sub(lambda match: env.get(match[1] or match[2] or match[3], match[0]), text)


def _script(step: yaml.Node, around: list[yaml.Node], row: dict[str, str]) -> str:
    """The commands of a step without comments."""
    return _filled(_COMMENT.sub("", _text(_get(step, "run"), row)), step, around, row)


def _runs(step: yaml.Node, row: dict[str, str]) -> bool:
    """Whether a step runs in this job. If the matrix decides in a way that is not understood here, it does not count."""
    condition = _text(_get(step, "if"), {}).strip().removeprefix("${{").removesuffix("}}").strip()
    if condition == "false":
        return False
    values = {"runner.arch": "x64", "runner.os": "linux"}
    for part in condition.split("&&"):
        if match := _CONDITION.fullmatch(part.strip()):
            value = values.get(match[2]) or row.get(match[1], "")
            if (value.lower() == match[4].lower()) != (match[3] == "=="):
                return False
        elif re.search(r"\b(?:matrix|runner)\.", part):
            return False
    return True


def _uses(step: yaml.Node, action: str) -> bool:
    return _text(_get(step, "uses"), {}).lower().startswith((f"{action}@", f"{action}/"))


def _brings_qemu(step: yaml.Node, around: list[yaml.Node], row: dict[str, str]) -> bool:
    if _uses(step, "docker/setup-qemu-action"):
        platforms = _filled(_text(_get(step, "with", "platforms"), row), step, around, row)
        return not platforms or "all" in platforms or _ARM.search(platforms) is not None
    return _QEMU.search(_script(step, around, row)) is not None


def _line(node: yaml.Node, source: list[str] | None = None, script: str = "", position: int = 0) -> int:
    """The line of a value, or of a position in a script. ``source`` are the lines of the file."""
    first = node.start_mark.line + 1
    style = getattr(node, "style", None)
    if source and style == "|":
        return first + 1 + script.count("\n", 0, position)
    if source and style == ">":  # its lines are joined, so the option has to show the place
        inside = range(first, min(node.end_mark.line + 1, len(source)))
        return next((number + 1 for number in inside if re.search(r"--(?:platform|target)\b", source[number])), first)
    return first


def _wheels(step: yaml.Node, around: list[yaml.Node], row: dict[str, str]) -> yaml.Node | None:
    """Where cibuildwheel gets arm64 as an architecture. It tests every wheel, in a container of this architecture."""
    if not (_uses(step, "pypa/cibuildwheel") or "cibuildwheel" in _script(step, around, row)):
        return None
    for name in ("CIBW_ARCHS_LINUX", "CIBW_ARCHS"):  # the special one and the nearest one win
        for place in (step, *around):
            if node := _get(place, "env", name):
                return node if re.search(r"\b(?:aarch64|all)\b", _text(node, row)) else None
    return None


def _places(step: yaml.Node, around: list[yaml.Node], row: dict[str, str], qemu: bool,
            source: list[str]) -> Iterator[tuple[int, str]]:
    """Line and what runs there."""
    platforms = _get(step, "with", "platforms")
    if qemu and platforms and _uses(step, "docker/build-push-action") and _ARM.search(
            _filled(_text(platforms, row), step, around, row)):
        yield _line(platforms), "this image for arm64 is built"
    arch = _get(step, "with", "arch")
    if arch and _uses(step, "uraimo/run-on-arch-action") and _ARM.search(
            _filled(_text(arch, row), step, around, row)):
        yield _line(arch), "these commands for arm64 run"
    if wheels := _wheels(step, around, row):
        yield _line(wheels), "these wheels for arm64 are built and tested"
    if run := _get(step, "run"):
        script = _script(step, around, row)
        for match in _DOCKER.finditer(script) if qemu else ():
            yield _line(run, source, script, match.start()), "this container for arm64 is built or runs"
        for match in _CROSS.finditer(script):
            yield _line(run, source, script, match.start()), "this program for arm64 runs"


def check(data: bytes) -> list[tuple[int, str]]:
    """Line and text of every place."""
    try:
        root = yaml.compose(data, Loader=getattr(yaml, "CSafeLoader", yaml.SafeLoader))
    except (yaml.YAMLError, RecursionError):
        return []  # actionlint reports it
    source = data.decode("utf-8", "replace").split("\n")
    found = set()
    jobs = _get(root, "jobs")
    for _name, job in _pairs(jobs):
        try:
            rows = _rows(_get(job, "strategy", "matrix"))
        except RecursionError:  # an alias that contains itself
            continue
        for row in rows:
            if not _x86(job, row):
                continue
            around = [job, root]
            steps = [step for step in _items(_get(job, "steps")) if _runs(step, row)]
            qemu = any(_brings_qemu(step, around, row) for step in steps)
            found |= {place for step in steps for place in _places(step, around, row, qemu, source)}
    return [(line, (f"{what} with emulation on an x86 runner, which takes several times as long as on a native one. GitHub has "
             "runners with arm64 for Linux (such as ubuntu-24.04-arm), free of charge in public repositories. Severity low. "
             "No finding if the Dockerfile compiles on $BUILDPLATFORM and starts nothing for arm64."))
            for line, what in sorted(found)]


def main(paths: list[str]) -> None:
    for path in paths:
        for line, text in check(Path(path).read_bytes()):
            print(json.dumps({"file": path, "line": line, "rule": RULE, "text": text}))


if __name__ == "__main__":
    main(sys.argv[1:])
