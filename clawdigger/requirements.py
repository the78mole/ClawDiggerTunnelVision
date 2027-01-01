"""Checks the tree of requirements in StrictDoc documents (.sdoc), without a language model.

This is a small reader of its own. StrictDoc would load ``strictdoc_config.py``,
which is a program that a pull request could change, and it stops at the first
error. Nothing here runs or loads anything from the repository.

Only what the pull request causes is reported: the same checks run before and
after the change, and what was wrong before is left out.

@relation(REV-039, scope=file)
"""

from __future__ import annotations

import ast
import re
import tomllib
from collections.abc import Iterable
from dataclasses import dataclass, field
from fnmatch import fnmatchcase
from functools import cached_property
from pathlib import PurePosixPath

from clawdigger.analysers import MAX_FILE
from clawdigger.settings import StatusNames
from clawdigger.snapshot import Snapshot, split_lines
from clawdigger.texts import Texts

MAX_DOCUMENTS = 1000
MAX_SHOWN = 30  # changed requirements with their tree
MAX_OPEN = 100  # requirements that are not finished and that no changed code names
MAX_PLACES = 8
MAX_DEPTH = 6

_CONFIGS = ("strictdoc_config.py", "strictdoc.toml")
_HEADER = re.compile(r"\[{1,2}(/?[A-Z][A-Z0-9_]*)\]{1,2}")
_FIELD = re.compile(r"([A-Z][A-Z0-9_-]*(?: [A-Z0-9_-]+)*):(?: (.*))?")
_ITEM = re.compile(r"(?:- |  )([A-Z]+): (.+)")
#: Blocks that hold no requirement.
_NO_REQUIREMENT = {"DOCUMENT", "GRAMMAR", "DOCUMENT_FROM_FILE", "SECTION", "TEXT"}
_SCOPE = re.compile(r"\bscope\s*=\s*(\w+)")
_MARKER = re.compile(r"@relation\(([^()]{1,500})\)")
#: Text of every kind of problem. The German one is in ``texts``.
TEXTS = {
    "syntax": "StrictDoc cannot read this document: a line is neither a node nor a field, or a text has no end (<<<).",
    "duplicate-uid": "The UID {0} also exists at {1}.",
    "missing-target": "{0} names {1} as {2}, but {1} does not exist.",
    "cycle": "The parents form a circle: {0}.",
    "without-parent": "{0} has no parent, although requirements of this level need one.",
    "lost-parent": "{0} has no parent any more. Before the change it was {1}.",
    "without-code": "No code names {0} any more. Before the change it was {1}.",
    "unapproved": "{0} still has the status {1}, so nobody has approved it yet, but there is already code for it.",
    "scope-file": "This file names {0} requirements for all of its code, more than {1}. Markers at the functions say where each is fulfilled.",
    "scope-many": "One place names {0} requirements, more than {1}. It probably does too much.",
    "scope-places": "{0} has {1} places in the code, more than {2}. It is probably too coarse and should be split.",
    "scope-line": "The marker for {0} covers a single line in the function {1}. With scope=function, it says more.",
    "scope-block": "The marker for {0} covers a block in the function {1}, which only has {2} lines. Up to {3} lines, scope=function says more.",
    "scope-small-block": "The marker for {0} covers a block of {2} lines in the function {1}, fewer than {3}. A larger block or scope=function says more.",
    "unknown-requirement": "The code names the requirement {0}, which does not exist.",
}
#: What looks like a real UID and not like an example in a comment or a test.
_UID = re.compile(r"(?=.*\d)[\w.:/-]{2,100}")
_GIVEN = re.compile(r"\bUID\W{1,6}([\w.:/-]+)")
_PROSE = (".sdoc", ".sgra", ".md", ".rst", ".txt", ".adoc", ".html")


@dataclass
class Relation:
    kind: str  # "Parent", "Child", "File" or a type of the project
    target: str
    line: int


@dataclass
class Node:
    """A requirement, or another node of the grammar that can have relations."""

    path: str
    line: int
    kind: str
    uid: str = ""
    mid: str = ""
    title: str = ""
    status: str = ""
    last_line: int = 0
    relations: list[Relation] = field(default_factory=list)

    @property
    def place(self) -> str:
        return f"{self.path}:{self.line}"

    @property
    def label(self) -> str:
        text = f'{self.uid} "{self.title[:120]}"' if self.title else self.uid
        return text.replace("`", "'")  # the report shows it in a block of code


@dataclass(frozen=True)
class Marker:
    """A comment in the code that names requirements."""

    path: str
    line: int
    uids: tuple[str, ...]
    scope: str

    @property
    def whole_file(self) -> bool:
        return self.scope == "file"


@dataclass(frozen=True)
class Problem:
    """``key`` is the same before and after the change, also if lines move."""

    key: tuple[str, ...]
    path: str
    line: int
    #: What fills the gaps of the text in ``TEXTS``.
    values: tuple[str, ...] = ()

    def text(self, t: Texts) -> str:
        return t(TEXTS[self.rule], *self.values)

    @property
    def rule(self) -> str:
        return self.key[0]


def read(path: str, data: bytes) -> tuple[list[Node], list[Problem]]:
    """The nodes of one document, and the first line that cannot be read."""
    nodes: list[Node] = []
    node: Node | None = None
    lines = split_lines(data)
    free = False  # inside a [FREETEXT], which older documents have
    block = 0  # line where a text of several lines begins
    list_field = False
    error = 0
    for number, line in enumerate(lines, 1):
        if block:
            if line.rstrip() == "<<<":
                block = 0
            continue
        if free:
            free = line.strip() != "[/FREETEXT]"
            continue
        if match := _HEADER.fullmatch(line.strip()) if line.startswith("[") else None:
            free = match[1] == "FREETEXT"
            node, list_field = None, False
            if not free and not match[1].startswith("/"):
                node = Node(path, number, match[1])
                nodes.append(node)
        elif not line.strip() or line.startswith(" ") and not list_field:
            continue
        elif list_field and (match := _ITEM.fullmatch(line.rstrip())):
            if node:
                _add_item(node, match[1], match[2], number)
        elif match := _FIELD.fullmatch(line.rstrip()):
            name, value = match[1], (match[2] or "").strip()
            list_field = name in ("RELATIONS", "REFS")
            if value == ">>>":
                block = number
            elif node:
                _set(node, name, value)
        elif not line.startswith((" ", "-")):
            error = error or number
    # Not strict: without any node, None is left over.
    for before, after in zip(nodes, [*nodes[1:], None], strict=False):
        before.last_line = after.line - 1 if after else len(lines)
        while not lines[before.last_line - 1].strip():
            before.last_line -= 1
    error = error or block  # a text without an end
    return nodes, [Problem(("syntax", path), path, error)] if error else []


def _set(node: Node, name: str, value: str) -> None:
    if name == "UID":
        node.uid = value
    elif name == "MID":
        node.mid = value
    elif name == "TITLE":
        node.title = value
    elif name == "STATUS":
        node.status = value


def _add_item(node: Node, name: str, value: str, line: int) -> None:
    if name == "TYPE":
        node.relations.append(Relation(value.strip(), "", line))
    elif name == "VALUE" and node.relations:
        node.relations[-1].target = value.strip()
        node.relations[-1].line = line


class Projects:
    """The StrictDoc projects of the repository: folders with a configuration, and which documents belong to them."""

    def __init__(self, snapshot: Snapshot) -> None:
        configs = {str(PurePosixPath(path).parent): path for path in snapshot.tree
                   if PurePosixPath(path).name in _CONFIGS}
        self._roots = set(configs)
        self._wanted = {self.of(path) for path in snapshot.touched_files}
        self._masks = {}
        for root in self._wanted & self._roots:
            # Only from the state before the change, so that a pull request cannot hide a document.
            # Without a pull request, the present state is the trusted one.
            read = snapshot.content if snapshot.is_whole else snapshot.base_content
            text = (read(configs[root]) or b"").decode("utf-8", "replace")
            self._masks[root] = _masks(configs[root], text)

    def of(self, path: str) -> str:
        return next((str(folder) for folder in PurePosixPath(path).parents if str(folder) in self._roots), "")

    def chosen(self, path: str) -> bool:
        root = self.of(path)
        if root not in self._wanted:
            return False
        include, exclude = self._masks.get(root, ([], []))
        inside = path if root in ("", ".") else path.removeprefix(f"{root}/")
        return (not include or any(mask.fullmatch(inside) for mask in include)) and not any(
            mask.fullmatch(inside) for mask in exclude)


def _masks(path: str, text: str) -> tuple[list[re.Pattern[str]], list[re.Pattern[str]]]:
    """Which documents the configuration includes and excludes. Python is only parsed and never run."""
    found: dict[str, object] = {}
    names = ("include_doc_paths", "exclude_doc_paths")
    try:
        if path.endswith(".toml"):
            found = tomllib.loads(text).get("project", {})
        else:
            for part in ast.walk(ast.parse(text)):
                if isinstance(part, ast.keyword) and part.arg in names:
                    found[part.arg] = ast.literal_eval(part.value)
    except (SyntaxError, ValueError, RecursionError, AttributeError):
        return [], []
    lists = [found.get(name) for name in names]
    include, exclude = ([_mask(item) for item in given if isinstance(item, str)] if isinstance(given, list) else []
                        for given in lists)
    return include, exclude


def _mask(text: str) -> re.Pattern[str]:
    pattern = re.escape(text.lstrip("/")).replace(r"\*\*", ".*").replace(r"\*", "[^/]*")
    if not text.startswith(("/", "**")):
        pattern = "(?:.*/)?" + pattern
    return re.compile(pattern + (".*" if text.endswith("/") else "" if text.endswith("*") else "(?:/.*)?"))


class Tree:
    """All requirements of one commit. Every StrictDoc project of the repository has names of its own."""

    def __init__(self, snapshot: Snapshot, projects: Projects) -> None:
        self._snapshot = snapshot
        self.project = projects.of
        self.documents: dict[str, list[Node]] = {}
        self.syntax: list[Problem] = []
        paths = [path for path, entry in snapshot.tree.items()
                 if path.endswith(".sdoc") and entry.regular and entry.size <= MAX_FILE and projects.chosen(path)]
        for path, data in snapshot.contents(paths[:MAX_DOCUMENTS]).items():
            nodes, problems = read(path, data)
            self.documents[path] = nodes
            self.syntax += problems
        self.nodes: dict[tuple[str, str], Node] = {}
        self.duplicates: list[tuple[Node, Node]] = []
        for path, nodes in self.documents.items():
            for node in nodes:
                if not node.uid:
                    continue
                first = self.nodes.setdefault((self.project(path), node.uid), node)
                if first is not node:
                    self.duplicates.append((first, node))
        self._mids = {(self.project(node.path), node.mid): node for nodes in self.documents.values()
                      for node in nodes if node.mid}

    def find(self, path: str, name: str) -> Node | None:
        key = self.project(path), name
        return self.nodes.get(key) or self._mids.get(key)

    def contents(self, paths: Iterable[str], largest: int) -> dict[str, bytes]:
        """Files of this commit, without those that are larger."""
        return self._snapshot.contents([path for path in paths if self._snapshot.tree[path].size <= largest])

    @cached_property
    def requirements(self) -> list[Node]:
        return [node for nodes in self.documents.values() for node in nodes
                if node.uid and node.kind not in _NO_REQUIREMENT]

    @cached_property
    def _links(self) -> tuple[dict[int, list[Node]], dict[int, list[Node]]]:
        up: dict[int, list[Node]] = {}
        down: dict[int, list[Node]] = {}
        for nodes in self.documents.values():
            for node in nodes:
                for relation in node.relations:
                    other = self.find(node.path, relation.target)
                    if other is None or relation.kind not in ("Parent", "Child"):
                        continue
                    child, parent = (node, other) if relation.kind == "Parent" else (other, node)
                    up.setdefault(id(child), []).append(parent)
                    down.setdefault(id(parent), []).append(child)
        return up, down

    def parents(self, node: Node) -> list[Node]:
        return self._links[0].get(id(node), [])

    def children(self, node: Node) -> list[Node]:
        return self._links[1].get(id(node), [])

    @cached_property
    def markers(self) -> list[Marker]:
        found = []
        for path, line, text in self._snapshot.word("@relation"):
            if path.endswith(_PROSE):
                continue
            for match in _MARKER.finditer(text[:2000]):
                parts = [part.strip() for part in match[1].split(",")]
                uids = tuple(part for part in parts if part and "=" not in part)
                if len(uids) < len(parts):  # Without "scope=" it is no marker of StrictDoc.
                    scope = _SCOPE.search(match[1])
                    found.append(Marker(path, line, uids, scope[1] if scope else ""))
        return found

    @cached_property
    def places(self) -> dict[str, list[str]]:
        """Where the code names a requirement."""
        found: dict[str, list[str]] = {}
        for marker in self.markers:
            for uid in marker.uids:
                found.setdefault(uid, []).append(f"{marker.path}:{marker.line}")
        return found

    @cached_property
    def _named(self) -> dict[int, list[Marker]]:
        found: dict[int, list[Marker]] = {}
        for marker in self.markers:
            for uid in marker.uids:
                if node := self.find(marker.path, uid):
                    found.setdefault(id(node), []).append(marker)
        return found

    def same(self, node: Node, other: Tree) -> Node | None:
        """A requirement of the tree ``other`` in this one, also if only one of them has its present UID."""
        found = (self.find(node.path, node.mid) if node.mid else None) or self.find(node.path, node.uid)
        if found or not node.title:
            return found
        # Without an MID, a new UID can only be recognised by the title.
        return next((old for old in self.requirements if old.title == node.title
                     and self.project(old.path) == other.project(node.path) and not other.find(old.path, old.uid)), None)

    def named_by(self, node: Node) -> list[Marker]:
        """The places in the code of the same project that name a requirement."""
        return self._named.get(id(node), [])

    @cached_property
    def elsewhere(self) -> set[str]:
        """UIDs in files that are not read here, such as Markdown, comments or excluded documents."""
        return {uid for _path, _line, text in self._snapshot.word("UID") for uid in _GIVEN.findall(text[:2000])}

    # Checks --------------------------------------------------------------

    def problems(self) -> Iterable[Problem]:
        """What is wrong whatever the project wants."""
        yield from self.syntax
        for first, second in self.duplicates:
            for node, other in ((first, second), (second, first)):
                yield Problem(("duplicate-uid", self.project(node.path), node.uid), node.path, node.line,
                              (node.uid, other.place))
        for nodes in self.documents.values():
            for node in nodes:
                for relation in node.relations:
                    if relation.kind in ("Parent", "Child") and not self.find(node.path, relation.target):
                        yield Problem(("missing-target", node.uid or node.path, relation.target), node.path, relation.line,
                                      (node.uid or node.kind, relation.target, relation.kind))
        yield from self._cycles()
        with_nodes = {project for project, _uid in self.nodes}
        for marker in self.markers:
            if self.project(marker.path) in with_nodes:
                for uid in marker.uids:
                    if not self.find(marker.path, uid) and _UID.fullmatch(uid):
                        yield Problem(("unknown-requirement", uid), marker.path, marker.line,
                                      (uid,))

    def _cycles(self) -> Iterable[Problem]:
        state: dict[int, int] = {}  # 1: on the current way, 2: done
        for start in self.requirements:
            if id(start) in state:
                continue
            way, open_parents = [start], [iter(self.parents(start))]
            state[id(start)] = 1
            while way:
                parent = next(open_parents[-1], None)
                if parent is None:
                    state[id(way.pop())] = 2
                    open_parents.pop()
                elif id(parent) not in state:
                    state[id(parent)] = 1
                    way.append(parent)
                    open_parents.append(iter(self.parents(parent)))
                elif state[id(parent)] == 1:
                    circle = way[next(n for n, node in enumerate(way) if node is parent):]
                    names = " -> ".join([*(node.uid for node in circle), parent.uid])
                    for node in circle:
                        yield Problem(("cycle", *sorted(node.uid for node in circle)), node.path, node.line,
                                      (names,))


def _needs_parent(node: Node, before: Tree, patterns: tuple[str, ...] | None) -> bool:
    """Decided by the settings. Without them, by the other requirements of the document before the change.

    @relation(REV-116, scope=function)
    """
    if patterns is not None:
        return any(fnmatchcase(node.uid, pattern) for pattern in patterns)
    others = [other for other in before.documents.get(node.path, ())
              if other.uid and other.uid != node.uid and other.kind == node.kind]
    return len(others) >= 2 and all(before.parents(other) for other in others)


def _new(after: Tree, before: Tree, changed: dict[str, set[int]]) -> list[Problem]:
    old = {problem.key for problem in before.problems()}
    chosen: dict[tuple[str, ...], Problem] = {}
    for problem in after.problems():
        if problem.key in old or (problem.rule in ("missing-target", "unknown-requirement")
                                  and problem.key[-1] in after.elsewhere):
            continue
        # The same problem can stand in several places. A changed line fits best.
        if problem.key not in chosen or (problem.line in changed.get(problem.path, ())
                                         and chosen[problem.key].line not in changed.get(chosen[problem.key].path, ())):
            chosen[problem.key] = problem
    return list(chosen.values())


def _without_parent(after: Tree, before: Tree, patterns: tuple[str, ...] | None) -> Iterable[Problem]:
    for node in after.requirements:
        # A parent that does not exist has a message of its own.
        if after.parents(node) or any(relation.kind == "Parent" for relation in node.relations):
            continue
        old = before.find(node.path, node.uid)
        if old and not before.parents(old):
            continue
        if old and patterns is None:
            names = ", ".join(parent.uid for parent in before.parents(old))
            yield Problem(("lost-parent", node.uid), node.path, node.line, (node.uid, names))
        elif _needs_parent(node, before, patterns):
            yield Problem(("without-parent", node.uid), node.path, node.line, (node.uid,))


def _without_code(after: Tree, before: Tree) -> Iterable[Problem]:
    for node in after.requirements:
        if node.uid in before.places and node.uid not in after.places:
            yield Problem(("without-code", node.uid), node.path, node.line,
                          (node.uid, before.places[node.uid][0]))


def _unapproved(after: Tree, before: Tree, changed: dict[str, set[int]],
                names: StatusNames) -> Iterable[tuple[Node, Problem]]:
    """Requirements without an approval that have code since this change.

    @relation(REV-133, scope=function)
    """
    for node in after.requirements:
        markers = after.named_by(node) if names.stage(node.status) == "proposed" else []
        if not markers:
            continue
        old = before.same(node, after)
        if old and names.stage(old.status) == "proposed" and before.named_by(old):
            continue
        marker = next((marker for marker in markers if marker.line in changed.get(marker.path, ())), markers[0])
        yield node, Problem(("unapproved", after.project(node.path), node.uid), marker.path, marker.line,
                            (node.uid, node.status))


@dataclass
class Result:
    problems: list[Problem] = field(default_factory=list)
    tree: list[str] = field(default_factory=list)
    status: list[str] = field(default_factory=list)  # requirements whose status the change could affect
    scopes: list[str] = field(default_factory=list)  # markers of the change with their size
    trees: tuple[Tree, Tree] | None = field(default=None, compare=False, repr=False)  # after and before the change


def check(snapshot: Snapshot, patterns: tuple[str, ...] | None = None, names: StatusNames | None = None,
          every: bool = False) -> Result:
    """Compares the requirements before and after the change. With ``names``, also their status.

    ``every`` asks for the trees of every change, also of one that only takes lines away from the code.
    """
    documents = [path for path in snapshot.touched_files if path.endswith(".sdoc")]
    if not any(path.endswith(".sdoc") for path in [*documents, *snapshot.tree]):
        return Result()
    projects = Projects(snapshot)
    after = Tree(snapshot, projects)
    linked = _linked(snapshot, after)
    if not every and not names and not documents and not linked and not any("@relation" in line for line in snapshot.removed_lines):
        return Result()
    before = Tree(Snapshot(snapshot.repo, snapshot.base, snapshot.base), projects)
    problems = [*_new(after, before, snapshot.changed_lines), *_without_parent(after, before, patterns),
                *_without_code(after, before)]
    result = Result(problems, _show(snapshot, after, before, linked), trees=(after, before))
    if names:
        unapproved = list(_unapproved(after, before, snapshot.changed_lines, names))
        problems += [problem for _node, problem in unapproved]
        touched = [*_changed(snapshot, after), *_nodes(linked, after), *_lost(snapshot, projects, after, before)]
        result.status = _status(touched, after, before, {id(node) for node, _problem in unapproved}, names)
    return result


def _linked(snapshot: Snapshot, after: Tree) -> list[tuple[str, str]]:
    """Requirements that the changed code names: for every changed line the nearest marker above it.

    Gives the file and the UID, which can also be unknown.
    """
    by_file: dict[str, list[Marker]] = {}
    for marker in after.markers:
        if marker.path in snapshot.changed_lines:
            by_file.setdefault(marker.path, []).append(marker)
    found: dict[tuple[str, str], None] = {}
    for path, markers in by_file.items():
        for number in sorted(snapshot.changed_lines[path]):
            above = [marker for marker in markers if marker.line <= number and not marker.whole_file]
            for marker in [*above[-1:], *(marker for marker in markers if marker.whole_file)]:
                found.update(dict.fromkeys((path, uid) for uid in marker.uids))
    return list(found)


def _nodes(linked: list[tuple[str, str]], tree: Tree) -> list[Node]:
    return list({id(node): node for path, uid in linked if (node := tree.find(path, uid))}.values())


def _lost(snapshot: Snapshot, projects: Projects, after: Tree, before: Tree) -> list[Node]:
    """Requirements whose code or tests lost lines. Such lines only exist in the state before the change."""
    if snapshot.is_whole:
        return []
    back = snapshot.reversed()
    start = Tree(back, projects) if snapshot.since else before  # an earlier push can have added what this one removes
    return [node for old in _nodes(_linked(back, start), start) if (node := after.same(old, start))]


def _changed(snapshot: Snapshot, after: Tree) -> list[Node]:
    return [node for node in after.requirements
            if any(node.line <= number <= node.last_line for number in snapshot.changed_lines.get(node.path, ()))]


def _status(nodes: list[Node], after: Tree, before: Tree, reported: set[int], names: StatusNames) -> list[str]:
    """The status of every requirement that the change touches, and the open ones that it could implement.

    @relation(REV-133, scope=function)
    """
    def state(node: Node) -> str:
        return " [reported by the fixed check]" if id(node) in reported else ""

    touched = {id(node): node for node in nodes}
    waiting = [node for node in after.requirements
               if id(node) not in touched and names.stage(node.status) in ("proposed", "agreed")]
    lines = []
    for node in list(touched.values())[:MAX_SHOWN]:
        old = before.same(node, after)
        was = f" (before the change: {_shown(old)})" if old and old.status != node.status else ""
        places = [f"{marker.path}:{marker.line}" for marker in after.named_by(node)]
        more = f" and {len(places) - MAX_PLACES} more" if len(places) > MAX_PLACES else ""
        lines.append(f"{node.label} ({node.place}): {_shown(node)}{was}, "
                     f"code: {', '.join(places[:MAX_PLACES]) or 'none'}{more}{state(node)}")
    if len(touched) > MAX_SHOWN:
        lines.append(f"{len(touched) - MAX_SHOWN} more requirements that the change touches")
    if waiting:
        lines.append("Not finished yet, and not named by the changed code:")
        lines += [f"{node.label} ({node.place}): {_shown(node)}{state(node)}" for node in waiting[:MAX_OPEN]]
    if len(waiting) > MAX_OPEN:
        lines.append(f"{len(waiting) - MAX_OPEN} more")
    return [*names.lines(), *lines] if lines else []


def _shown(node: Node) -> str:
    return node.status[:40].replace("`", "'") or "no status"


def _show(snapshot: Snapshot, after: Tree, before: Tree, linked: list[tuple[str, str]]) -> list[str]:
    """The tree around every requirement that the change touches."""
    changed = _changed(snapshot, after)
    lines: list[str] = []
    for node in changed[:MAX_SHOWN]:
        state = "changed" if before.find(node.path, node.uid) else "new"
        lines += [f"{node.label} ({state}, {node.place})", *_around(node, after)]
    if len(changed) > MAX_SHOWN:
        lines.append(f"{len(changed) - MAX_SHOWN} more changed requirements")
    for node in [node for node in before.requirements if not after.find(node.path, node.uid)][:MAX_SHOWN]:
        lines.append(f"{node.label} (removed, was in {node.path})")
        lines += [f"  child before: {child.label}" for child in before.children(node)[:MAX_PLACES]]
        lines += [f"  code: {place}" for place in after.places.get(node.uid, [])[:MAX_PLACES]]
    shown = {id(node) for node in changed[:MAX_SHOWN]}
    for node in [node for node in _nodes(linked, after) if id(node) not in shown][:MAX_SHOWN]:
        lines.append(f"{node.label} (named by changed code, {node.place})")
    return lines


def _around(node: Node, tree: Tree) -> list[str]:
    lines = []
    way, seen, depth = [node], {id(node)}, 0
    while way and depth < MAX_DEPTH:
        depth += 1
        above = []
        for parent in (parent for below in way for parent in tree.parents(below)):
            if id(parent) not in seen:
                seen.add(id(parent))
                above.append(parent)
        lines += [f"  {'parent' if depth == 1 else 'above'}: {parent.label} ({parent.place})"
                  for parent in above[:MAX_PLACES]]
        way = above[:MAX_PLACES]
    if not tree.parents(node):
        lines.append("  parent: none")
    children = tree.children(node)
    lines += [f"  child: {child.label} ({child.place})" for child in children[:MAX_PLACES]]
    places = tree.places.get(node.uid, [])
    lines += [f"  code: {place}" for place in places[:MAX_PLACES]]
    for kind, count in (("children", len(children)), ("places in the code", len(places))):
        if count > MAX_PLACES:
            lines.append(f"  {count - MAX_PLACES} more {kind}")
    return lines
