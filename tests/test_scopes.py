"""How much code a marker for requirements covers. @relation(REV-140, scope=file)"""

from __future__ import annotations

from pathlib import Path

import pytest
from test_requirements import doc, node, repo  # noqa: F401 (pytest finds fixtures by their name)
from test_review import FakeProvider, change, commit, git

from clawdigger import requirements, scopes
from clawdigger.review import MAX_FACTS, Finding, Review, _add_requirements, review
from clawdigger.settings import (
    ReviewSettings,
    ScopeLimits,
    for_repository,
    installation,
)
from clawdigger.snapshot import Snapshot
from clawdigger.texts import Texts

UIDS = [f"A-{number}" for number in range(1, 10)]


def marker(scope: str, *uids: str) -> str:
    return f"@relation({', '.join(uids or UIDS[:1])}, scope={scope})"


def function(lines: int, *inside: str, name: str = "f", mark: str = "") -> str:
    """A function with so many lines, where ``inside`` comes first."""
    body = [*([f'"""{mark}"""'] if mark else []), *inside]
    return "\n".join([f"def {name}():", *(f"    {line}" for line in body), *["    a = 1"] * (lines - len(body) - 1)]) + "\n"


def block(lines: int, *uids: str) -> list[str]:
    return [f"# {marker('range_start', *uids)}", *["b = 2"] * lines, f"# {marker('range_end', *uids)}"]


@pytest.fixture
def code(repo: Path) -> Path:  # noqa: F811
    commit(repo, {"a.sdoc": doc(*map(node, UIDS))})
    return repo


def look(snapshot: Snapshot, limits: ScopeLimits | None = None) -> tuple[list[tuple[str, str, int]], list[str]]:
    trees = requirements.check(snapshot, (), every=True).trees
    if not trees:
        return [], []
    problems, lines = scopes.check(snapshot, *trees, limits or ScopeLimits())
    assert all("{" not in problem.text(Texts("German")) for problem in problems)
    return [(problem.rule, problem.path, problem.line) for problem in problems], lines[1:]


@pytest.mark.parametrize(("files", "expected"), [
    ({"b.py": f'"""{marker("file", *UIDS[:4])}"""\n'}, [("scope-file", "b.py", 1)]),
    ({"b.yml": f"# {marker('file', *UIDS[:2])}\n# {marker('file', *UIDS[2:4])}\n"}, [("scope-file", "b.yml", 1)]),
    ({"b.py": f'"""{marker("file", *UIDS[:3])}"""\n'}, []),
    ({"b.c": f"// {marker('function', *UIDS[:4])}\nvoid f() {{}}\n"}, [("scope-many", "b.c", 1)]),
    ({"b.py": function(5, mark=marker("function", *UIDS[:3]))}, []),
    ({"b.py": function(6, mark=f"{marker('function', *UIDS[:2])}\n\n    {marker('function', *UIDS[2:4])}")}, [("scope-many", "b.py", 2)]),
    ({"b.c": f"// {marker('function', *UIDS[:2])}\n// {marker('function', *UIDS[2:4])}\nvoid f() {{}}\n"}, [("scope-many", "b.c", 1)]),
    ({"b.c": f"// {marker('function', *UIDS[:2])}\nvoid f() {{}}\n// {marker('function', *UIDS[2:4])}\nvoid g() {{}}\n"}, []),
    ({"b.py": function(9, *(line for uid in UIDS[:4] for line in (f"# {marker('function', uid)}", f"def {uid[0]}{uid[2]}(): pass")))}, []),
    ({"b.py": f"# {marker('function', *UIDS[:2])}\n# {marker('function', *UIDS[2:4])}\n@a\n" + function(3)}, [("scope-many", "b.py", 1)]),
    ({"b.py": function(50, *block(6, *UIDS[:2]), *block(6, *UIDS[2:4]))}, []),
    ({"b.py": function(5, f"# {marker('line')}", "b = 2")}, [("scope-line", "b.py", 2)]),
    ({"b.py": f"# {marker('line')}\nB = 2\n"}, []),
    ({"b.py": function(40, *block(9))}, [("scope-block", "b.py", 2)]),
    ({"b.py": function(41, *block(4))}, [("scope-small-block", "b.py", 2)]),
    ({"b.py": function(41, *block(5))}, []),
    ({"b.py": "\n".join(block(2)) + "\n"}, []),  # constants
    ({"b.c": "void f() {\n" + "\n".join(f"// {line}" for line in block(1)) + "\n}\n"}, []),  # not measured
    ({"b.py": function(9, *block(3)) + "no python\n"}, []),
    ({"b.py": function(9, *block(3)[:-1])}, []),  # without an end
])
def test_every_limit(code: Path, files: dict[str, str], expected: list[tuple[str, str, int]]) -> None:
    assert look(change(code, files))[0] == expected


def test_too_many_places(code: Path) -> None:
    """Tests and the end of a block do not count. What was so before is no news, also under another UID."""
    places = {f"m{number}.py": function(3, mark=marker("function")) for number in range(4)}
    tests = {f"{name}.py": function(3, mark=marker("function")) for name in ("tests/x", "test_y", "pkg/z_test")}
    commit(code, places | tests | {"n.py": "\n".join(block(3)) + "\n"})
    assert look(change(code, {"m9.py": function(4, mark=marker("function"))}))[0] == [("scope-places", "m9.py", 2)]
    assert look(change(code, {"m9.py": function(5, mark=marker("function"))}))[0] == []
    renamed = {path: text.replace("A-1,", "B-1,") for path, text in places.items()}
    sdoc = doc(*map(node, UIDS)).replace("UID: A-1\n", "UID: B-1\n")
    new = {"n.py": "\n".join(block(3, "B-1")) + "\n", "m9.py": function(3, mark=marker("function", "B-1"))}
    assert look(change(code, renamed | new | {"a.sdoc": sdoc}))[0] == []


def test_only_what_the_change_makes_worse(code: Path) -> None:
    old = (f'"""{marker("file", *UIDS[:4])}"""\n' + function(6, *block(2)) + function(5, f"# {marker('line', 'A-5')}", "b = 2", name="g")
           + function(4, mark=marker("function", *UIDS[:5]), name="h"))
    commit(code, {"b.py": old})
    assert look(change(code, {"b.py": "# more\n" + old.replace("a = 1", "a = 3")}))[0] == []
    git(code, "mv", "b.py", "c.py")
    assert look(change(code, {"c.py": old + "# more\n"}))[0] == []
    worse = old.replace(marker("file", *UIDS[:4]), marker("file", *UIDS[:5])).replace(
        marker("function", *UIDS[:5]), marker("function", *UIDS[:6]))
    assert [rule for rule, _, _ in look(change(code, {"c.py": worse}))[0]] == ["scope-file", "scope-many"]


def test_other_names_are_no_news(code: Path) -> None:
    """Neither of a requirement nor of a function."""
    old = (function(6, *block(2)) + function(5, f"# {marker('line')}", "b = 2", name="g")
           + function(4, mark=marker("function", *UIDS[:4]), name="h"))
    commit(code, {"b.py": old})
    sdoc = doc(*map(node, UIDS)).replace("UID: A-1\n", "UID: B-1\n")
    assert look(change(code, {"a.sdoc": sdoc, "b.py": old.replace("A-1,", "B-1,").replace("def ", "def new_")}))[0] == []


def test_each_old_marker_stands_for_one(code: Path) -> None:
    small, many = function(50, *block(2)), function(4, mark=marker("function", *UIDS[:4]), name="g")
    commit(code, {"b.py": small + many})
    more = function(50, *block(2), *block(2)) + many + many.replace("def g", "def h")
    assert [rule for rule, _, _ in look(change(code, {"b.py": more}))[0]] == ["scope-many", "scope-small-block"]


def test_change_that_only_deletes(code: Path) -> None:
    commit(code, {"b.py": function(50, *block(6))})
    snapshot = change(code, {"b.py": function(46, *block(2))})
    assert look(snapshot) == ([("scope-small-block", "b.py", 2)], [])
    result = review(snapshot, FakeProvider({"findings": []}, {"findings": []}, {"decisions": []}), "", run_analysers=lambda _s: [],
                    settings=ReviewSettings(clean_code=False, check_scope=True))
    assert [finding.rule for finding in result.findings] == ["scope-small-block"]


def test_large_files_are_not_parsed(monkeypatch: pytest.MonkeyPatch) -> None:
    """The syntax tree of a large file could take all the memory."""
    source = function(5).encode()
    assert scopes.measure("a.py", source).functions == 1
    monkeypatch.setattr(scopes, "MAX_MEASURED", len(source) - 1)
    assert scopes.measure("a.py", source).functions is None


def test_strange_encoding_is_no_error() -> None:
    """The parser can see more lines than the file has."""
    source = b"# coding: raw_unicode_escape\n" + b"\\u000a" * 20 + b"def f(): pass\n"
    assert [unit.first for unit in scopes.measure("a.py", source).units] == [22]


def test_scopes_take_no_place_of_an_error(code: Path) -> None:
    """An error in the requirements blocks, a scope does not."""
    scope = [Finding("defect", "scope-line", "low", "b.py", line, "", "", "StrictDoc", search=0, key=("scope-line", str(line)))
             for line in range(MAX_FACTS + 1)]
    error = Finding("defect", "duplicate-uid", "medium", "a.sdoc", 1, "", "", "StrictDoc", search=0, key=("duplicate-uid", "A-1"))
    result = Review("", "", "", 0, [])
    _add_requirements([*scope, error], scope[:MAX_FACTS], result)
    assert error in result.findings
    assert (len(result.findings), len(result.dropped)) == (MAX_FACTS + 1, 1)


def test_whole_repository_reports_everything(code: Path) -> None:
    head = commit(code, {"b.py": function(6, *block(2))})
    assert look(Snapshot.whole(code, head))[0] == [("scope-block", "b.py", 2)]


def test_model_gets_the_sizes(code: Path) -> None:
    """Only of markers that the change sets, and where something is left to judge."""
    commit(code, {"old.py": f'"""{marker("file")}"""\n'})
    classes = (f'class C:\n    """{marker("class", "A-2")}"""\n\n    def a(self):\n        pass\n\n    def b(self):\n        pass\n')
    _, lines = look(change(code, {
        "old.py": f'"""{marker("file")}"""\nx = 1\n',
        "b.py": f'"""{marker("file", "A-1")}"""\n{classes}' + function(50, *block(6, "A-3")) + function(3, mark=marker("function", "A-4"), name="g")
                + function(60, mark=marker("function", "A-5"), name="h") + function(5, *block(1, "A-6"), name="i")
                + f"# {marker('function', 'A-8')}\n# more\n@a\n@b\n" + function(45, name="j"),
        "b.c": f"// {marker('function', 'A-7')}\nvoid f() {{}}\n"}))
    assert lines == [
        "b.c:1 scope=function A-7: lines not counted",
        "b.py:1 scope=file A-1: 7 functions in the file",
        "b.py:3 scope=class A-2: class C with 2 methods",
        "b.py:11 scope=range_start A-3: 6 lines of the function f with 50 lines",
        "b.py:64 scope=function A-5: function h with 60 lines",
        "b.py:124 scope=range_start A-6: 1 lines of the function i with 5 lines [reported by the fixed check]",
        "b.py:128 scope=function A-8: function j with 45 lines"]


@pytest.mark.parametrize("on", [True, False])
def test_in_the_review(code: Path, on: bool) -> None:
    provider = FakeProvider({"findings": []}, {"findings": []}, {"decisions": []})
    snapshot = change(code, {"b.py": function(6, *block(2))})
    result = review(snapshot, provider, "", run_analysers=lambda _s: [],
                    settings=ReviewSettings(clean_code=False, check_scope=on, language="German"))
    (system, material, _task) = provider.prompts[0]
    assert ("# Scope of @relation markers" in system, "scopes of @relation markers\nA function is long from 41" in material) == (on, on)
    assert [(found.rule, found.severity, found.text) for found in result.findings] == ([(
        "scope-block", "low", ("Der Marker für A-1 deckt einen Block in der Funktion f ab, die nur 6 Zeilen hat. "
        "Bis 40 Zeilen sagt scope=function mehr."))] if on else [])


def test_settings(code: Path) -> None:
    server = installation("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\n"
                          "review: {requirements: {scope: {max_uids: 2, min_block: 1}}}\n")
    own = for_repository(server, "requirements: {scope: {enabled: true, min_block: 7}}\n")
    assert (server.review.check_scope, own.check_scope) == (False, True)
    assert own.scope_limits == ScopeLimits(max_uids=2, min_block=7)
    snapshot = change(code, {"b.py": function(45, *block(6))})
    assert look(snapshot, own.scope_limits)[0] == [("scope-small-block", "b.py", 2)]
