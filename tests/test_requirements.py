"""The fixed check of requirements in StrictDoc documents."""

from __future__ import annotations

from pathlib import Path

import pytest
from test_review import FakeProvider, change, commit, git

from clawdigger import requirements
from clawdigger.output import markdown
from clawdigger.review import MAX_FACTS, review
from clawdigger.settings import ReviewSettings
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
