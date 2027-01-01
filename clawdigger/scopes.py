"""Measures how much code a ``@relation`` marker covers, without a language model.

A marker for a whole file says little about where a requirement is fulfilled, and one for a single line says
little about how. Counting is done here. Whether enough of a function or a file serves the requirement is a
question for the model, which gets the numbers.

Only Python files are measured inside, because only Python can be read here without another program. They are
parsed and never run.

@relation(REV-140, scope=file)
"""

from __future__ import annotations

import ast
import re
import warnings
from collections.abc import Callable, Iterable
from dataclasses import dataclass
from functools import cached_property

from clawdigger.requirements import MAX_SHOWN, Marker, Node, Problem, Tree
from clawdigger.settings import ScopeLimits
from clawdigger.snapshot import Snapshot

_TEST = re.compile(r"(?:^|/)(?:tests?|testing|__tests__|spec)/|(?:^|/)test_[^/]*$|(?:_test|\.test|\.spec|Tests?)\.\w+$")


@dataclass(frozen=True)
class _Unit:
    """A function or a class."""

    name: str
    first: int
    last: int
    is_class: bool
    functions: int  # directly in a class

    @property
    def lines(self) -> int:
        return self.last - self.first + 1


@dataclass(frozen=True)
class _Code:
    """What can be measured in one file. ``functions`` is ``None`` if it cannot be read."""

    units: tuple[_Unit, ...] = ()
    functions: int | None = None

    def around(self, line: int, is_class: bool = False) -> _Unit | None:
        """The smallest function, or class, that contains a line."""
        return min((unit for unit in self.units if unit.is_class == is_class and unit.first <= line <= unit.last),
                   key=lambda unit: unit.lines, default=None)


@dataclass(frozen=True)
class _Place:
    """A marker that begins a scope. ``lines`` are those of a block, without its markers, 0 for everything else."""

    marker: Marker
    lines: int = 0


def measure(path: str, data: bytes) -> _Code:
    if not path.endswith((".py", ".pyi")):
        return _Code()
    try:
        with warnings.catch_warnings():  # about the code of others, which does not belong into the log
            warnings.simplefilter("ignore")
            tree = ast.parse(data)
    except (SyntaxError, ValueError, RecursionError, MemoryError):
        return _Code()
    units, functions = [], 0
    below: list[tuple[ast.AST, str]] = [(tree, "")]
    while below:
        node, name = below.pop()
        inside = name
        if isinstance(node, ast.FunctionDef | ast.AsyncFunctionDef | ast.ClassDef):
            inside = f"{name}{node.name}."
            own = sum(isinstance(child, ast.FunctionDef | ast.AsyncFunctionDef) for child in node.body)
            units.append(_Unit(inside[:-1], node.lineno, node.end_lineno or node.lineno, isinstance(node, ast.ClassDef), own))
            functions += not isinstance(node, ast.ClassDef)
        below += [(child, inside) for child in ast.iter_child_nodes(node)]
    return _Code(tuple(units), functions)


def places(markers: Iterable[Marker]) -> list[_Place]:
    """The markers of one file with the length of their blocks. The end of a block is no place of its own."""
    found: list[_Place] = []
    begun: dict[tuple[str, ...], int] = {}  # where in ``found`` a block begins that has no end yet
    for marker in sorted(markers, key=lambda marker: marker.line):
        if marker.scope != "range_end":
            if marker.scope == "range_start":
                begun[marker.uids] = len(found)
            found.append(_Place(marker))
        elif (at := begun.pop(marker.uids, None)) is not None:
            found[at] = _Place(found[at].marker, marker.line - found[at].marker.line - 1)
    return found


class _State:
    """The markers of one commit."""

    def __init__(self, tree: Tree, read: Callable[[list[str]], dict[str, bytes]], limits: ScopeLimits) -> None:
        self.tree, self._read, self._limits = tree, read, limits

    @cached_property
    def places(self) -> dict[str, list[_Place]]:
        by_file: dict[str, list[Marker]] = {}
        for marker in self.tree.markers:
            by_file.setdefault(marker.path, []).append(marker)
        return {path: places(markers) for path, markers in by_file.items()}

    def code(self, paths: Iterable[str]) -> dict[str, _Code]:
        return {path: measure(path, data) for path, data in self._read([path for path in paths if path in self.places]).items()}

    def whole_file(self, path: str) -> list[str]:
        """The UIDs that a file names for all of its code."""
        return list(dict.fromkeys(uid for place in self.places.get(path, ()) if place.marker.whole_file
                                  for uid in place.marker.uids))

    def in_code(self, node: Node) -> list[Marker]:
        """The places that fulfil a requirement, without the tests."""
        return [marker for marker in self.tree.named_by(node) if marker.scope != "range_end" and not _TEST.search(marker.path)]

    def small(self, path: str, code: _Code) -> Iterable[tuple[Marker, Problem]]:
        """Blocks and lines in a function for which another scope says more."""
        for place in self.places.get(path, ()):
            marker = place.marker
            unit = code.around(marker.line)
            if not unit or marker.scope not in ("line", "range_start") or (marker.scope == "range_start" and not place.lines):
                continue
            uids = ", ".join(marker.uids)
            if marker.scope == "line":
                rule, values = "scope-line", (uids, unit.name)
            elif unit.lines <= self._limits.long_function:
                rule, values = "scope-block", (uids, unit.name, str(unit.lines), str(self._limits.long_function))
            elif place.lines < self._limits.min_block:
                rule, values = "scope-small-block", (uids, unit.name, str(place.lines), str(self._limits.min_block))
            else:
                continue
            yield marker, Problem((rule, unit.name, *marker.uids), path, marker.line, values)


def check(snapshot: Snapshot, after: Tree, before: Tree, limits: ScopeLimits) -> tuple[list[Problem], list[str]]:
    """What the change makes worse, and the scopes that it sets, with numbers for the model."""
    new, old = _State(after, snapshot.contents, limits), _State(before, _reader(snapshot), limits)
    paths = [path for path in snapshot.changed_lines if path in new.places]
    names = {path: snapshot.renamed_files.get(path, path) for path in paths} if not snapshot.is_whole else {}
    code = new.code(paths)
    problems = [*_many(new, old, paths, names, limits), *_small(new, old, code, names),
                *_scattered(new, old, snapshot.changed_lines, limits)]
    # The others say nothing about how much code the marker covers.
    reported = {(problem.path, problem.line) for problem in problems if problem.rule not in ("scope-many", "scope-places")}
    lines = [f"{line}{' [reported by the fixed check]' if (place.marker.path, place.marker.line) in reported else ''}"
             for path in paths for place in new.places[path] if place.marker.line in snapshot.changed_lines[path]
             if (line := _described(place, code.get(path, _Code()), limits))]
    more = [f"{len(lines) - MAX_SHOWN} more"] if len(lines) > MAX_SHOWN else []
    return problems, [*_limits(limits), *lines[:MAX_SHOWN], *more] if lines else []


def _reader(snapshot: Snapshot) -> Callable[[list[str]], dict[str, bytes]]:
    return Snapshot(snapshot.repo, snapshot.base, snapshot.base).contents


def _many(new: _State, old: _State, paths: list[str], names: dict[str, str], limits: ScopeLimits) -> Iterable[Problem]:
    """Files and functions that name too many requirements, and more than before."""
    for path in paths:
        was = names.get(path, path)
        uids = new.whole_file(path)
        if len(uids) > max(limits.max_uids, len(old.whole_file(was))):
            line = next(place.marker.line for place in new.places[path] if place.marker.whole_file)
            yield Problem(("scope-file",), path, line, (str(len(uids)), str(limits.max_uids)))
        known = [set(place.marker.uids) for place in old.places.get(was, ()) if not place.marker.whole_file]
        for marker in (place.marker for place in new.places[path]):
            if not marker.whole_file and len(set(marker.uids)) > limits.max_uids and not any(
                    set(marker.uids) <= uids for uids in known):
                yield Problem(("scope-many", *marker.uids), path, marker.line, (str(len(set(marker.uids))), str(limits.max_uids)))


def _small(new: _State, old: _State, code: dict[str, _Code], names: dict[str, str]) -> Iterable[Problem]:
    earlier = old.code({names.get(path, path) for path in code})
    for path, now in code.items():
        was = names.get(path, path)
        known = {problem.key for _, problem in old.small(was, earlier.get(was, _Code()))}
        yield from (problem for _, problem in new.small(path, now) if problem.key not in known)


def _scattered(new: _State, old: _State, changed: dict[str, set[int]], limits: ScopeLimits) -> Iterable[Problem]:
    """Requirements with too many places in the code, and more than before."""
    for node in new.tree.requirements:
        markers = new.in_code(node)
        if len(markers) <= limits.max_places:
            continue
        # A new UID alone is no new place.
        earlier = old.tree.same(node, new.tree)
        if earlier and len(old.in_code(earlier)) >= len(markers):
            continue
        marker = next((marker for marker in markers if marker.line in changed.get(marker.path, ())), markers[0])
        yield Problem(("scope-places", new.tree.project(node.path), node.uid), marker.path, marker.line,
                      (node.uid, str(len(markers)), str(limits.max_places)))


def _described(place: _Place, code: _Code, limits: ScopeLimits) -> str:
    """One marker with what can be counted, or nothing if there is nothing to judge."""
    marker = place.marker
    unit = code.around(marker.line, marker.scope == "class")
    if marker.scope == "file":
        size = f"{code.functions} functions in the file" if code.functions is not None else "functions not counted"
    elif marker.scope == "class":
        size = f"class {unit.name} with {unit.functions} methods" if unit else "methods not counted"
    elif marker.scope == "function":
        if code.functions is not None and (not unit or unit.lines <= limits.long_function):
            return ""
        size = f"function {unit.name} with {unit.lines} lines" if unit else "lines not counted"
    elif marker.scope == "range_start" and place.lines:
        size = f"{place.lines} lines" + (f" of the function {unit.name} with {unit.lines} lines" if unit else "")
    else:
        return ""
    return f"{marker.path}:{marker.line} scope={marker.scope} {', '.join(marker.uids)}: {size}".replace("`", "'")


def _limits(limits: ScopeLimits) -> list[str]:
    return [(f"A function is long from {limits.long_function + 1} lines on. A block in a function has at least "
            f"{limits.min_block} lines. Classes and files: at least {limits.min_share} % of the functions serve the requirement.")]
