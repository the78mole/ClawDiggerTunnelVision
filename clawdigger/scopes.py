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
from collections.abc import Iterable
from dataclasses import dataclass
from functools import cached_property

from clawdigger.requirements import MAX_SHOWN, Marker, Node, Problem, Tree
from clawdigger.settings import ScopeLimits
from clawdigger.snapshot import Snapshot

#: The syntax tree takes up to 800 times the size of the file.
MAX_MEASURED = 400_000
_MEASURED = (".py", ".pyi")
_TEST = re.compile(r"(?:^|/)(?:tests?|testing|__tests__|spec)/|(?:^|/)test_[^/]*$|(?:_test|\.test|\.spec|Tests?)\.\w+$")


@dataclass(frozen=True)
class _Unit:
    """A function or a class."""

    name: str
    first: int
    last: int
    is_class: bool
    functions: int  # directly in a class
    above: int  # first line of the comments and decorators that stand right above it

    @property
    def lines(self) -> int:
        return self.last - self.first + 1


@dataclass(frozen=True)
class _Code:
    """What can be measured in one file. ``functions`` is ``None`` if it cannot be read."""

    units: tuple[_Unit, ...] = ()
    functions: int | None = None

    def of(self, marker: Marker) -> _Unit | None:
        """The function or class that a marker stands for. It can stand in it or in a comment right above it."""
        is_class = marker.scope == "class"
        return next((unit for unit in self.units if unit.is_class == is_class and unit.above <= marker.line < unit.first),
                    None) or self.around(marker.line, is_class)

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
    if not path.endswith(_MEASURED) or len(data) > MAX_MEASURED:
        return _Code()
    try:
        with warnings.catch_warnings():  # about the code of others, which does not belong into the log
            warnings.simplefilter("ignore")
            tree = ast.parse(data)
    except (SyntaxError, ValueError, RecursionError, MemoryError):
        return _Code()
    units, functions = [], 0
    # As the parser counts. Only a strange encoding can make it count more lines, and then no comment is found.
    comments = {number for number, line in enumerate(re.split(rb"\r\n|\r|\n", data), 1) if line.lstrip().startswith(b"#")}
    below: list[tuple[ast.AST, str]] = [(tree, "")]
    while below:
        node, name = below.pop()
        inside = name
        if isinstance(node, ast.FunctionDef | ast.AsyncFunctionDef | ast.ClassDef):
            inside = f"{name}{node.name}."
            own = sum(isinstance(child, ast.FunctionDef | ast.AsyncFunctionDef) for child in node.body)
            above = min([node.lineno, *(part.lineno for part in node.decorator_list)])
            while above - 1 in comments:
                above -= 1
            units.append(_Unit(inside[:-1], node.lineno, node.end_lineno or node.lineno, isinstance(node, ast.ClassDef), own, above))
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


#: The requirements that a problem is about.
_Found = tuple[tuple[str, ...], Problem]


class _State:
    """The markers of one commit."""

    def __init__(self, tree: Tree, limits: ScopeLimits) -> None:
        self.tree, self._limits = tree, limits

    @cached_property
    def places(self) -> dict[str, list[_Place]]:
        by_file: dict[str, list[Marker]] = {}
        for marker in self.tree.markers:
            by_file.setdefault(marker.path, []).append(marker)
        return {path: places(markers) for path, markers in by_file.items()}

    def code(self, paths: Iterable[str]) -> dict[str, _Code]:
        wanted = [path for path in paths if path in self.places and path.endswith(_MEASURED)]
        return {path: measure(path, data) for path, data in self.tree.contents(wanted, MAX_MEASURED).items()}

    def uid_of(self, path: str, uid: str, other: _State) -> str:
        """The UID that a requirement of the state ``other`` has in this one."""
        node = other.tree.find(path, uid)
        same = self.tree.same(node, other.tree) if node else None
        return same.uid if same else uid

    def whole_file(self, path: str) -> list[str]:
        """The UIDs that a file names for all of its code."""
        return list(dict.fromkeys(uid for place in self.places.get(path, ()) if place.marker.whole_file
                                  for uid in place.marker.uids))

    def in_code(self, node: Node) -> list[Marker]:
        """The places that fulfil a requirement, without the tests."""
        return [marker for marker in self.tree.named_by(node) if marker.scope != "range_end" and not _TEST.search(marker.path)]

    def crowded(self, path: str, code: _Code, changed: Iterable[int] = ()) -> Iterable[_Found]:
        """Functions, classes and blocks that name too many requirements, also if several markers share them."""
        groups: list[tuple[_Unit | None, list[Marker]]] = []
        for marker in (place.marker for place in self.places.get(path, ()) if not place.marker.whole_file):
            unit = code.of(marker) if marker.scope in ("function", "class") else None
            last_unit, last = groups[-1] if groups else (None, [])
            # Where nothing is measured, and above a function, markers in lines next to each other belong together.
            if last and last[-1].scope == marker.scope in ("function", "class") and unit == last_unit and (
                    unit or marker.line - last[-1].line <= 1):
                last.append(marker)
            else:
                groups.append((unit, [marker]))
        for _, markers in groups:
            uids = tuple(dict.fromkeys(uid for marker in markers for uid in marker.uids))
            if len(uids) > self._limits.max_uids:
                line = next((marker.line for marker in markers if marker.line in changed), markers[0].line)
                yield uids, Problem(("scope-many", *uids), path, line, (str(len(uids)), str(self._limits.max_uids)))

    def small(self, path: str, code: _Code) -> Iterable[_Found]:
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
            yield marker.uids, Problem((rule, unit.name, *marker.uids), path, marker.line, values)


def check(snapshot: Snapshot, after: Tree, before: Tree, limits: ScopeLimits) -> tuple[list[Problem], list[str]]:
    """What the change makes worse, and the scopes that it sets, with numbers for the model."""
    new, old = _State(after, limits), _State(before, limits)
    changed = snapshot.changed_lines
    paths = [path for path in changed if path in new.places]
    names = {path: snapshot.renamed_files.get(path, path) for path in paths} if not snapshot.is_whole else {}
    code, earlier = new.code(paths), old.code(names.values())
    problems = []
    for path in paths:
        was, lines = names.get(path, path), changed[path]
        now, then = code.get(path, _Code()), earlier.get(was, _Code())
        uids = new.whole_file(path)
        if len(uids) > max(limits.max_uids, len(old.whole_file(was))):
            line = next(place.marker.line for place in new.places[path] if place.marker.whole_file)
            problems.append(Problem(("scope-file",), path, line, (str(len(uids)), str(limits.max_uids))))
        problems += _worse(new.crowded(path, now, lines), old.crowded(was, then), new, old, lines)
        problems += _worse(new.small(path, now), old.small(was, then), new, old, lines)
    # The others say nothing about how much code the marker covers.
    reported = {(problem.path, problem.line) for problem in problems if problem.rule != "scope-many"}
    problems += _scattered(new, old, changed, limits)
    shown = [f"{line}{' [reported by the fixed check]' if (path, place.marker.line) in reported else ''}"
             for path in paths for place in new.places[path] if place.marker.line in changed[path]
             if (line := _described(place, code.get(path, _Code()), limits))]
    more = [f"{len(shown) - MAX_SHOWN} more"] if len(shown) > MAX_SHOWN else []
    return problems, [*_limits(limits), *shown[:MAX_SHOWN], *more] if shown else []


def _worse(found: Iterable[_Found], earlier: Iterable[_Found], new: _State, old: _State, changed: set[int]) -> Iterable[Problem]:
    """The problems of one file without those that it had before, each of which stands for one of now.

    Another UID for the same requirement, or another name of the function, is no news.
    """
    left = sorted((set(uids) for uids, _ in earlier), key=len)
    for uids, problem in sorted(found, key=lambda entry: entry[1].line in changed):  # a changed line is rather the new one
        was = {old.uid_of(problem.path, uid, new) for uid in uids}
        if known := next((known for known in left if was <= known), None):
            left.remove(known)
        else:
            yield problem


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
    unit = code.of(marker) if marker.scope in ("function", "class") else code.around(marker.line)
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
