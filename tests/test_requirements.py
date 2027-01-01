"""The fixed check of requirements in StrictDoc documents."""

from __future__ import annotations

from pathlib import Path

import pytest
from test_review import FakeProvider, change, commit, git

from clawdigger import requirements
from clawdigger.output import markdown
from clawdigger.review import MAX_FACTS, Review, review
from clawdigger.settings import ReviewSettings, StatusNames
from clawdigger.snapshot import Snapshot
from clawdigger.texts import Texts

CONFIG = "raise SystemExit('never run')\n"


def node(uid: str, *parents: str, text: str = "It must work.") -> str:
    relations = "".join(f"- TYPE: Parent\n  VALUE: {parent}\n" for parent in parents)
    return (f"[REQUIREMENT]\nUID: {uid}\nTITLE: Title of {uid}\nSTATEMENT: >>>\n{text}\n<<<\n"
            + (f"RELATIONS:\n{relations}" if parents else "") + "\n")


def doc(*nodes: str) -> str:
    return "[DOCUMENT]\nTITLE: Document\n\n" + "".join(nodes)


USER = doc(node("UR-1"), node("UR-2"))
SYSTEM = doc(node("SYS-1", "UR-1"), node("SYS-2", "UR-2"))
CODE = "# @relation(SYS-1, scope=function)\ndef f():\n    return 1\n"


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    git(tmp_path, "init", "-q")
    commit(tmp_path, {"strictdoc_config.py": CONFIG, "user.sdoc": USER, "system.sdoc": SYSTEM, "code.py": CODE})
    return tmp_path


def found(repo: Path, files: dict[str, str], patterns: tuple[str, ...] | None = None) -> list[tuple[str, str]]:
    result = requirements.check(change(repo, files), patterns)
    return [(problem.rule, problem.text(Texts("English"))) for problem in result.problems]


def rules(repo: Path, files: dict[str, str], patterns: tuple[str, ...] | None = None) -> set[str]:
    return {rule for rule, _text in found(repo, files, patterns)}


@pytest.mark.parametrize(("rule", "files"), [
    ("syntax", {"new.sdoc": doc(node("UR-3")) + "no field\n"}),
    ("syntax", {"new.sdoc": doc(node("UR-3")).replace("<<<", "")}),
    ("duplicate-uid", {"new.sdoc": doc(node("UR-1"))}),
    ("missing-target", {"system.sdoc": SYSTEM + node("SYS-3", "UR-9")}),
    ("missing-target", {"user.sdoc": doc(node("UR-1"))}),
    ("cycle", {"user.sdoc": doc(node("UR-1", "SYS-1"), node("UR-2"))}),
    ("without-parent", {"system.sdoc": SYSTEM + node("SYS-3")}),
    ("lost-parent", {"system.sdoc": doc(node("SYS-1"), node("SYS-2", "UR-2"))}),
    ("without-code", {"code.py": "def f():\n    return 1\n"}),
    ("unknown-requirement", {"code.py": CODE + "# @relation(SYS-7, scope=line)\n"}),
])
def test_every_rule(repo: Path, rule: str, files: dict[str, str]) -> None:
    """@relation(REV-039, REV-116, scope=function)"""
    assert rules(repo, files) == {rule}


@pytest.mark.parametrize("files", [
    {"system.sdoc": SYSTEM + node("SYS-3", "UR-1")},
    {"system.sdoc": SYSTEM.replace("It must", "It should")},
    {"user.sdoc": USER + node("UR-3")},  # the highest level has no parents
    {"new.sdoc": doc(node("NEW-1"))},  # nothing says which level it is
    {"code.py": CODE + "# @relation(name, scope=function)\n# see @relation(SYS-9)\n"},
    {"README.md": "@relation(SYS-9, scope=function)\n"},
    {"empty.sdoc": ""},
    {"new.sdoc": doc(node("SYS-3", "EXT-1")), "other.md": "**UID:** EXT-1\n"},
    {"new.sdoc": doc(node("UR-3").replace("STATEMENT", "TEST-LEVEL: Unit\nSTATEMENT"))},
    {"new.sdoc": doc(node("UR-3", text="[REQUIREMENT]\n    <<<\nno field"))},
])
def test_correct_changes_give_no_message(repo: Path, files: dict[str, str]) -> None:
    """@relation(REV-039, scope=function)"""
    assert found(repo, files) == []


def test_old_errors_are_not_reported(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    old = doc(node("OLD-1", "GONE-1"), node("OLD-2"), node("OLD-2"), "no field\n")
    commit(repo, {"old.sdoc": old, "old.py": "# @relation(GONE-2, scope=file)\n"})
    assert rules(repo, {"old.sdoc": "\n" + old, "code.py": CODE + "# more\n"}, ("OLD-*",)) == set()


def test_moved_document(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    commit(repo, {"system.sdoc": SYSTEM + node("SYS-3", "GONE-1") + node("SYS-4")})
    (repo / "system.sdoc").rename(repo / "moved.sdoc")
    assert rules(repo, {}) == set()


def test_setting_decides_who_needs_a_parent(repo: Path) -> None:
    """@relation(REV-039, REV-116, scope=function)"""
    files = {"new.sdoc": doc(node("LOW-1"), node("TOP-1"))}
    (problem,) = found(repo, files, ("LOW-*",))
    assert problem == ("without-parent", "LOW-1 has no parent, although requirements of this level need one.")
    assert rules(repo, {"system.sdoc": SYSTEM + node("SYS-3")}, ()) == set()


def test_child_relation_counts_as_parent(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    child = "RELATIONS:\n- TYPE: Child\n  VALUE: SYS-3\n"
    assert rules(repo, {"user.sdoc": USER + node("UR-3").rstrip("\n") + "\n" + child,
                        "system.sdoc": SYSTEM + node("SYS-3")}) == set()


def test_projects_have_names_of_their_own(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    assert rules(repo, {"second/strictdoc.toml": "[project]\n", "second/a.sdoc": USER}) == set()


def test_configuration_chooses_documents_only_from_before(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    chosen = 'def config():\n    return Config(include_doc_paths=["/docs/", "*.sdoc"], exclude_doc_paths=["/tests/**"])\n'
    broken = doc(node("UR-1")) + "no field\n"
    assert rules(repo, {"strictdoc_config.py": chosen, "tests/a.sdoc": broken}) == {"syntax", "duplicate-uid"}
    assert rules(repo, {"tests/b.sdoc": broken}) == set()
    assert rules(repo, {"docs/deep/b.sdoc": doc(node("UR-1"))}) == {"duplicate-uid"}


def test_model_gets_the_tree_and_cannot_drop_errors(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    snapshot = change(repo, {"system.sdoc": SYSTEM.replace("UR-1", "UR-9"), "code.py": CODE.replace("1\n", "2\n")})
    none = {"findings": []}
    provider = FakeProvider(none, none, {"decisions": []})
    result = review(snapshot, provider, "", run_analysers=lambda _s: [],
                    settings=ReviewSettings(clean_code=False, language="German"))
    (_system, material, task) = provider.prompts[0]
    assert 'SYS-1 "Title of SYS-1" (changed, system.sdoc:4)\n  parent: none\n  code: code.py:1' in material
    assert "The change touches requirements" in task
    (error,) = result.findings
    assert (error.rule, error.severity, error.path, error.line) == ("missing-target", "medium", "system.sdoc", 12)
    assert error.text == "SYS-1 nennt UR-9 als Parent, aber UR-9 gibt es nicht."
    text = markdown(result)
    assert "Found by a fixed check" in text
    assert "## Requirements" in text


def test_severity_and_number_of_messages(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    snapshot = change(repo, {"system.sdoc": SYSTEM + "".join(node(f"SYS-{n}") for n in range(3, 30))})
    for patterns, severity in ((None, "low"), (("SYS-*",), "medium")):
        provider = FakeProvider({"findings": []}, {"findings": []}, {"decisions": []})
        result = review(snapshot, provider, "", run_analysers=lambda _s: [],
                        settings=ReviewSettings(clean_code=False, need_parent=patterns))
        assert {error.severity for error in result.findings} == {severity}
        assert (len(result.findings), len(result.dropped)) == (MAX_FACTS, 27 - MAX_FACTS)


def test_changed_code_shows_its_requirement(repo: Path) -> None:
    """@relation(REV-039, scope=function)"""
    tree = requirements.check(change(repo, {"code.py": CODE.replace("return 1", "return 2")})).tree
    assert tree == ['SYS-1 "Title of SYS-1" (named by changed code, system.sdoc:4)']


def test_repository_without_requirements(tmp_path: Path) -> None:
    """@relation(REV-039, scope=function)"""
    git(tmp_path, "init", "-q")
    commit(tmp_path, {"a.py": "a = 1\n"})
    assert requirements.check(change(tmp_path, {"a.py": "# @relation(A-1, scope=file)\n"})) == requirements.Result()


def with_status(uid: str, status: str, mid: str = "") -> str:
    return node(uid).replace("TITLE", f"{f'MID: {mid}{chr(10)}' if mid else ''}STATUS: {status}\nTITLE", 1)


def status(repo: Path, files: dict[str, str]) -> requirements.Result:
    return requirements.check(change(repo, files), (), StatusNames())


def places(result: requirements.Result) -> list[tuple[str, str, int]]:
    return [(problem.rule, problem.path, problem.line) for problem in result.problems]


MARKED = CODE.replace("SYS-1", "A-1")


@pytest.mark.parametrize(("old", "files", "expected"), [
    (with_status("A-1", "Proposed"), {"b.py": MARKED}, [("unapproved", "b.py", 1)]),
    ("", {"a.sdoc": doc(with_status("A-1", "draft")), "b.py": MARKED}, [("unapproved", "b.py", 1)]),
    (with_status("A-1", "Agreed"), {"b.py": MARKED}, []),
    (with_status("A-1", "On hold"), {"b.py": MARKED}, []),
    (node("A-1"), {"b.py": MARKED}, []),
    (with_status("A-1", "Proposed"), {"b.py": MARKED, "a.sdoc": doc(with_status("A-1", "Agreed"))}, []),
    (with_status("A-1", "Proposed"), {"b.py": "def f():\n    return 1\n"}, []),
])
def test_code_for_a_proposed_requirement(
        repo: Path, old: str, files: dict[str, str], expected: list[tuple[str, str, int]]) -> None:
    """@relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(old)})
    assert places(status(repo, files)) == expected
    assert requirements.check(change(repo, {"c.py": MARKED}), ()).problems == []  # switched off


def test_code_from_before_is_not_reported(repo: Path) -> None:
    """Also if the requirement gets another UID. Back to proposed counts as new. @relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Proposed", "m1")), "b.py": MARKED})
    assert places(status(repo, {"c.py": MARKED})) == []
    assert places(status(repo, {"a.sdoc": doc(with_status("B-1", "Proposed", "m1")),
                                "b.py": CODE.replace("SYS-1", "B-1"), "c.py": ""})) == []
    commit(repo, {"a.sdoc": doc(with_status("B-1", "Agreed", "m1"))})
    assert places(status(repo, {"a.sdoc": doc(with_status("B-1", "Proposed", "m1"))})) == [("unapproved", "b.py", 1)]


def test_model_gets_the_status(repo: Path) -> None:
    """Also if the change names no requirement. @relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Agreed"), with_status("A-2", "Proposed"), with_status("A-3", "Verified")),
                  "b.py": MARKED})
    lines = status(repo, {"b.py": MARKED.replace("return 1", "return 2")}).status
    assert lines[:2] == ["proposed: Proposed, Draft", "agreed: Agreed, Approved, Accepted"]
    assert lines[4:] == ['A-1 "Title of A-1" (a.sdoc:4): Agreed, code: b.py:1',
                         "Not finished yet, and not named by the changed code:",
                         'A-2 "Title of A-2" (a.sdoc:12): Proposed']
    raised = status(repo, {"a.sdoc": doc(with_status("A-1", "Implemented"))}).status
    assert raised[4:] == ['A-1 "Title of A-1" (a.sdoc:4): Implemented (before the change: Agreed), code: b.py:1']
    assert status(repo, {"d.py": "a = 1\n"}).status == []  # nothing is open any more


@pytest.mark.parametrize("on", [True, False])
def test_status_in_the_review(repo: Path, on: bool) -> None:
    """@relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Proposed"))})
    provider = FakeProvider({"findings": []}, {"findings": []}, {"decisions": []})
    result = review(change(repo, {"b.py": MARKED}), provider, "", run_analysers=lambda _s: [],
                    settings=ReviewSettings(clean_code=False, check_status=on, language="German"))
    (system, material, _task) = provider.prompts[0]
    assert ("# Status of requirements" in system, "status of requirements\nproposed: Proposed" in material) == (on, on)
    assert [(error.rule, error.severity, error.path, error.line, error.text) for error in result.findings] == ([(
        "unapproved", "medium", "b.py", 1,
        "A-1 hat noch den Status Proposed, ist also nicht freigegeben, aber es gibt schon Code dafür.",
    )] if on else [])


@pytest.mark.parametrize("files", [{"test_b.py": "a = 1\n"}, {"b.py": MARKED.replace("    return 1\n", "    pass\n")}])
def test_removed_lines_show_the_status(repo: Path, files: dict[str, str]) -> None:
    """A deleted test or line can make a status wrong. @relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Verified")), "b.py": MARKED + "    # more\n",
                  "test_b.py": "a = 1\n" + MARKED})
    (line,) = status(repo, files).status[4:]
    assert line.startswith('A-1 "Title of A-1" (a.sdoc:4): Verified, code: b.py:1')


def test_status_with_the_same_uid_in_two_projects(repo: Path) -> None:
    """@relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Agreed")), "two/strictdoc.toml": "[project]\n",
                  "two/a.sdoc": doc(with_status("A-1", "Verified")), "b.py": MARKED, "two/b.py": MARKED})
    lines = status(repo, {"b.py": MARKED + "# more\n", "two/c.py": "a = 1\n"}).status
    assert lines[4:] == ['A-1 "Title of A-1" (a.sdoc:4): Agreed, code: b.py:1']


def test_new_uid_without_mid(repo: Path) -> None:
    """@relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Proposed")), "b.py": MARKED})
    renamed = doc(with_status("A-1", "Proposed")).replace("UID: A-1", "UID: B-1")
    assert places(status(repo, {"a.sdoc": renamed, "b.py": CODE.replace("SYS-1", "B-1")})) == []


def test_unapproved_stays_the_same_finding_in_another_file(repo: Path) -> None:
    """Also marks it for the model. @relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Proposed"))})
    base = git(repo, "rev-parse", "HEAD")
    settings = ReviewSettings(clean_code=False, check_status=True)

    def look(files: dict[str, str], **more: object) -> Review:
        provider = FakeProvider({"findings": []}, {"findings": []}, {"decisions": []})
        result = review(Snapshot.open(repo, base, commit(repo, files)), provider, "", run_analysers=lambda _s: [],
                        settings=settings, **more)
        assert "[reported by the fixed check]" in provider.prompts[0][1]
        return result

    first = look({"b.py": MARKED})
    second = look({"a.py": MARKED}, earlier=first.findings)
    assert ([finding.path for finding in second.findings], second.fixed) == (["a.py"], [])


def test_status_after_another_push(repo: Path) -> None:
    """A push can remove what an earlier one added. Old reports stay marked. @relation(REV-133, scope=function)"""
    commit(repo, {"a.sdoc": doc(with_status("A-1", "Implemented"), with_status("A-2", "Proposed"))})
    base = git(repo, "rev-parse", "HEAD")
    first = commit(repo, {"test_b.py": "a = 1\n" + MARKED, "c.py": CODE.replace("SYS-1", "A-2")})
    second = commit(repo, {"test_b.py": "a = 1\n"})
    lines = requirements.check(Snapshot.open(repo, base, second, since=first), (), StatusNames()).status
    assert lines[4:] == ['A-1 "Title of A-1" (a.sdoc:4): Implemented, code: none',
                         "Not finished yet, and not named by the changed code:",
                         'A-2 "Title of A-2" (a.sdoc:12): Proposed [reported by the fixed check]']
