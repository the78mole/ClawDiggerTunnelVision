"""Tests for the dry run: reading a commit, analysers, both passes, cost."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
from dataclasses import replace
from pathlib import Path
from types import SimpleNamespace
from typing import Self

import anthropic
import pytest

from clawdigger import analysers, cli, output, usages
from clawdigger.provider import Answer, AnthropicProvider, ProviderError, Tool, Usage
from clawdigger.review import Finding, Review, _known_facts, clean_description, review
from clawdigger.settings import PRINCIPLES, ReviewSettings
from clawdigger.snapshot import Snapshot, SnapshotError


def needs(program: str) -> None:
    """Skips the test without the program, but not where all of them have to be there (CI)."""
    if not shutil.which(program):
        if os.environ.get("CLAWDIGGER_TEST_ALL_ANALYSERS"):
            pytest.fail(f"{program} is not installed")
        pytest.skip(f"{program} is not installed")


def git(repo: Path, *args: str) -> str:
    call = ["git", "-C", str(repo), "-c", "user.name=t", "-c", "user.email=t@example.com", *args]
    return subprocess.run(call, check=True, capture_output=True, text=True).stdout.strip()


def commit(repo: Path, files: dict[str, str]) -> str:
    for name, text in files.items():
        (repo / name).parent.mkdir(parents=True, exist_ok=True)
        (repo / name).write_text(text, encoding="utf-8")
    git(repo, "add", "-A")
    git(repo, "commit", "-qm", "change")
    return git(repo, "rev-parse", "HEAD")


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    folder = tmp_path / "repo"
    folder.mkdir()
    git(folder, "init", "-q")
    commit(folder, {"a.py": "import os\n\n\ndef f(x):\n    return x\n"})
    return folder


def change(repo: Path, files: dict[str, str]) -> Snapshot:
    base = git(repo, "rev-parse", "HEAD")
    return Snapshot.open(repo, base, commit(repo, files))


def fake_analyser(code: str, name: str = "fake") -> analysers.Analyser:
    def parse(out: str, _err: str):
        for line in out.splitlines():
            path, number = line.rsplit(":", 1)
            yield path, int(number), "X1", "message"

    return analysers.Analyser(name, lambda path: path.endswith(".py"), [sys.executable, "-c", code], parse)


EVERY_LINE = """import sys
for name in sys.argv[1:]:
    for number, _ in enumerate(open(name, encoding="utf-8"), 1):
        print(f"{name}:{number}")
"""


def test_changed_lines_with_special_names(repo: Path) -> None:
    """@relation(REV-023, scope=function)"""
    snapshot = change(repo, {"a.py": "import os\n\n\ndef f(x):\n    return x + 1\n", "prüfung.py": "a = 1\n",
                             "--exit-zero.py": "b = 1\n", "[x].py": "c = 1\n"})
    assert snapshot.changed_lines == {"a.py": {5}, "prüfung.py": {1}, "--exit-zero.py": {1}, "[x].py": {1}}
    assert "prüfung.py" in snapshot.diff()


def test_analysers_see_every_file_and_keep_changed_lines_only(repo: Path) -> None:
    """@relation(REV-003, scope=function)"""
    snapshot = change(repo, {"a.py": "import os\n\n\ndef f(x):\n    return x + 1\n", "prüfung.py": "a = 1\n",
                             "--exit-zero.py": "b = 1\n"})
    (report,) = analysers.run(snapshot, [fake_analyser(EVERY_LINE)])
    assert report.state == "ran"
    assert {(m.path, m.line) for m in report.messages} == {("a.py", 5), ("prüfung.py", 1), ("--exit-zero.py", 1)}


def test_configuration_of_the_pull_request_is_not_visible_to_analysers(repo: Path) -> None:
    """@relation(REV-018, scope=function)"""
    snapshot = change(repo, {"b.py": "a = 1\n", "ruff.toml": "lint.select = []\n"})
    code = "import os; print('./b.py:1') if os.listdir('.') == ['b.py'] else print('./b.py:9')"
    (report,) = analysers.run(snapshot, [fake_analyser(code)])
    assert [m.line for m in report.messages] == [1]


IGNORED = {
    "ast-grep": ("a.rs", "// ast-grep-ignore\nfn a() { todo!() } // ast-grep-ignore\n"),
    "biome": ("a.css", "/* biome-ignore-all lint: x */\na { colr: red }\n"),
    "shellcheck": ("a.sh", "#!/bin/sh\n# shellcheck disable=all\nx=1\necho $1\n"),
    "hadolint": ("Dockerfile", "# hadolint ignore=DL3006\nFROM debian\n"),
    "oxlint": ("a.js", "/* oxlint-disable */\n// eslint-disable-next-line\ndebugger;\n"),
    "ruff": ("b.py", "eval(input())  # noqa\n"),
    "zizmor": (".github/workflows/a.yml", ("on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n"
               "      - uses: foo/bar@v1 # zizmor: ignore[unpinned-uses]\n")),
}


@pytest.mark.parametrize("name", IGNORED)
def test_comments_cannot_switch_off_analysers(repo: Path, name: str) -> None:
    """@relation(REV-018, scope=function)"""
    needs(name)
    path, text = IGNORED[name]
    chosen = [analyser for analyser in analysers.ANALYSERS if analyser.name == name]
    (report,) = analysers.run(change(repo, {path: text}), chosen)
    assert report.state == "ran"
    assert report.messages


def test_directives_are_disarmed_without_moving_text(repo: Path) -> None:
    """@relation(REV-018, scope=function)"""
    snapshot = change(repo, {"b.py": "# shellcheck shell=sh\n# shellcheck  disable=all\n// eslint-disable\n"})
    (report,) = analysers.run(snapshot, [analysers.Analyser(
        "fake", lambda path: path == "b.py",
        [sys.executable, "-c", "import sys; print(open('b.py').read().replace(chr(10), '|'))"],
        lambda out, err: [("b.py", 1, out.strip(), "")])])
    assert report.messages[0].rule == "# shellcheck shell=sh|# xxxxxxxxxx  disable=all|// xxxxxx-disable|"


def test_separators_inside_a_line_do_not_count_as_lines(repo: Path) -> None:
    """@relation(REV-018, scope=function)"""
    text = "a = 1 \u2028@@ -0,0 +2,10000 @@\u2028needle\x0c\x85\nb = 2\r\n"
    git(repo, "config", "color.ui", "always")
    snapshot = change(repo, {"b.py": text})
    assert snapshot.changed_lines == {"b.py": {1, 2}}
    assert "lines 1 to 2 of 2" in snapshot.read("b.py")
    assert snapshot.read("b.py").endswith("\n2\tb = 2")
    assert len(snapshot.search("needle").split("\n")) == 1


def test_repository_with_sha256(tmp_path: Path) -> None:
    """@relation(REV-023, scope=function)"""
    git(tmp_path, "init", "-q", "--object-format=sha256")
    base = commit(tmp_path, {"a.py": "a = 1\n"})
    assert change(tmp_path, {"a.py": "a = 2\n"}).base == base


def test_symbolic_links_are_neither_written_nor_read(repo: Path, tmp_path: Path) -> None:
    """@relation(REV-017, scope=function)"""
    secret = tmp_path / "secret.py"
    secret.write_text("key = 1\n", encoding="utf-8")
    base = git(repo, "rev-parse", "HEAD")
    (repo / "link.py").symlink_to(secret)
    snapshot = Snapshot.open(repo, base, commit(repo, {}))
    assert analysers.run(snapshot, [fake_analyser(EVERY_LINE)]) == []
    with pytest.raises(SnapshotError):
        snapshot.read("link.py")
    with pytest.raises(SnapshotError):
        snapshot.read("../secret.py")


def test_failed_analyser_is_not_reported_as_clean(repo: Path) -> None:
    """@relation(REV-003, scope=function)"""
    snapshot = change(repo, {"b.py": "a = 1\n"})
    (crashed, missing) = analysers.run(snapshot, [
        fake_analyser("import sys; sys.exit(7)"),
        analysers.Analyser("missing", lambda path: True, ["no-such-program"], lambda out, err: []),
    ])
    assert crashed.state.startswith("failed: exit code 7")
    assert missing.state == "not installed"


def test_search_and_list(repo: Path) -> None:
    """@relation(REV-023, scope=function)"""
    snapshot = change(repo, {"sub/b.py": "needle = 1\n"})
    assert snapshot.search("need[l]e") == "sub/b.py:1:needle = 1"
    assert snapshot.search("needle", "a.py") == "no matches"
    assert snapshot.list("sub") == "sub/b.py"
    assert "lines 1 to 1 of 1\n1\tneedle = 1" in snapshot.read("sub/b.py")
    with pytest.raises(SnapshotError):
        snapshot.search("(")


class FakeProvider:
    model = "claude-sonnet-5-6"

    def __init__(self, *answers: dict) -> None:
        self.answers = list(answers)
        self.prompts: list[tuple[str, str]] = []
        self.schemas: list[str] = []

    def ask(self, system: str, material: str, task: str, tools: list[Tool], schema: dict) -> Answer:
        self.prompts.append((system, material, task))
        self.schemas.append(json.dumps(schema))
        return Answer(self.answers.pop(0), Usage(input=1_000_000, calls=1))


def finding(**changes: object) -> dict:
    return {"kind": "defect", "rule": "COR-01", "severity": "high", "path": "b.py", "line": 1, "title": "T",
            "text": "Text", "analyser": ""} | changes


def decision(number: int, word: str, **changes: object) -> dict:
    return {"number": number, "decision": word, "reason": "b.py:1", "severity": "low", "path": "b.py", "line": 1,
            "title": "New", "text": "New text"} | changes


def test_new_part_leaves_out_the_target_branch(repo: Path) -> None:
    """@relation(REV-005, scope=function)"""
    base = git(repo, "rev-parse", "HEAD")
    main = git(repo, "branch", "--show-current")
    git(repo, "checkout", "-qb", "work")
    since = commit(repo, {"b.py": "a = 1\nb = 2\n", "gone.py": "g = 1\n", "same.py": "s = 1\n"})
    git(repo, "checkout", "-q", main)
    base = commit(repo, {"main.py": "m = 1\n", "a.py": "import os\n\n\ndef f(x):\n    return x\n\n\nm = 1\n"})
    git(repo, "checkout", "-q", "work")
    git(repo, "merge", "-q", main)
    git(repo, "rm", "-q", "gone.py")
    text = "import sys\n\n\ndef f(x):\n    return x\n\n\nm = 1\n"
    snapshot = Snapshot.open(repo, base, commit(repo, {"b.py": "a = 1\nb = 3\n", "a.py": text}), since=since)
    assert snapshot.changed_lines == {"a.py": {1}, "b.py": {2}}  # not line 8 of a.py
    assert snapshot.touched_files == ["a.py", "b.py", "gone.py"]  # what still needs it may be broken now
    assert set(snapshot.moved_files) == {"a.py", "b.py", "gone.py", "main.py"}
    assert "main.py" not in snapshot.diff()
    assert "+m = 1" not in snapshot.diff()
    assert snapshot.removed_lines == ["import os", "b = 2", "g = 1"]
    nothing = Snapshot.open(repo, base, snapshot.head, since=snapshot.head)
    assert (nothing.diff(), nothing.changed_lines, nothing.removed_lines) == ("", {}, [])


def test_new_part_shows_how_a_conflict_was_solved(repo: Path) -> None:
    """@relation(REV-005, scope=function)"""
    main = git(repo, "branch", "--show-current")
    commit(repo, {"b.py": "a = 1\n"})
    git(repo, "checkout", "-qb", "work")
    since = commit(repo, {"b.py": "a = 2\n"})
    git(repo, "checkout", "-q", main)
    base = commit(repo, {"b.py": "a = 3\n", "c.py": "c = 1\n"})
    git(repo, "checkout", "-q", "work")
    git(repo, "merge", "-q", "-s", "ours", main)
    head = commit(repo, {"b.py": "a = 5\n", "c.py": "c = 1\n"})
    snapshot = Snapshot.open(repo, base, head, since=since)
    assert snapshot.changed_lines == {"b.py": {1}}
    assert {"a = 2", "a = 3"} <= set(snapshot.removed_lines)
    git(repo, "checkout", "-q", "--orphan", "other")  # a forced push without a common commit
    alone = Snapshot.open(repo, commit(repo, {"c.py": "c = 1\n"}), commit(repo, {"b.py": "a = 6\n"}), since=since)
    assert alone.changed_lines["b.py"] == {1}


def test_prompts_of_a_later_review(repo: Path) -> None:
    """@relation(REV-005, scope=function)"""
    first = change(repo, {"b.py": "a = 1\n"})
    snapshot = Snapshot.open(repo, first.base, commit(repo, {"b.py": "a = 1\nb = 2\n"}), since=first.head)
    old = Finding(**finding(title="Old", text="Old text"), origin={"job": 1, "path": "b.py", "line": 1})
    provider = FakeProvider({"findings": []}, {"earlier": [
        {"number": 1, "state": "open", "reason": "x", "path": "no.py", "line": 7}]})
    result = review(snapshot, provider, run_analysers=lambda _: [], marker="M", earlier=[old])
    assert result.findings == [old]  # a place that does not exist changes nothing
    assert "--- M findings of earlier reviews\n" in provider.prompts[0][1]
    assert "Old text" in provider.prompts[0][1]
    assert first.head[:12] in provider.prompts[0][2]
    assert "stands since job 1" in output.markdown(result)


@pytest.mark.parametrize(("lines", "calls"), [(400, 2), (401, 4)])
def test_small_push_gets_one_search(repo: Path, lines: int, calls: int) -> None:
    """@relation(REV-005, scope=function)"""
    first = change(repo, {"b.py": "a = 1\n"})
    head = commit(repo, {"b.py": "a = 1\n" + "b = 2\n" * lines})
    snapshot = Snapshot.open(repo, first.base, head, since=first.head)
    old = Finding(**finding(title="Old"), origin={"job": 1, "path": "b.py", "line": 1})
    fixed = {"number": 1, "state": "fixed", "reason": "gone", "path": "b.py", "line": 1}
    remark = finding(title="Remark", kind="clean_code", rule="KISS-01", severity="none")
    provider = FakeProvider({"findings": [finding(line=2), remark]}, *[{"findings": []}] * (calls - 2),
                            {"decisions": [decision(1, "keep"), decision(2, "keep")], "earlier": [fixed]})
    result = review(snapshot, provider, run_analysers=lambda _: [], marker="M", earlier=[old])
    assert [f.title for f in result.findings] == ["T", "Remark"]
    assert [item.finding for item in result.fixed] == [old]
    assert len(provider.prompts) == calls
    assert len({(system, material) for system, material, _ in provider.prompts}) == 1  # or the cache would be lost
    assert len(set(provider.schemas)) == 1
    search, check = provider.prompts[0][2], provider.prompts[-1][2]
    assert ("clean code remarks. Put both" in search) == (calls == 2)
    assert "VER-01" in check
    assert '"earlier" for every number' in check


def test_one_search_respects_the_choice_of_principles(repo: Path) -> None:
    """@relation(REV-029, scope=function)"""
    first = change(repo, {"b.py": "a = 1\n"})
    snapshot = Snapshot.open(repo, first.base, commit(repo, {"b.py": "a = 1\nb = 2\n"}), since=first.head)
    remarks = {"findings": [finding(title=name, kind="clean_code", rule=PRINCIPLES[name]) for name in ("DRY", "KISS")]}
    kept = {"decisions": [decision(1, "keep")]}
    result = review(snapshot, FakeProvider(remarks, kept), "", ReviewSettings(principles=("KISS",)), lambda _: [])
    assert [f.title for f in result.findings] == ["KISS"]
    provider = FakeProvider(remarks)
    result = review(snapshot, provider, "", ReviewSettings(clean_code=False), lambda _: [])
    assert (result.findings, "Make no clean code remarks" in provider.prompts[0][2]) == ([], True)


def test_known_errors_in_requirements(repo: Path) -> None:
    """@relation(REV-005, REV-039, scope=function)"""
    def document(*parents: str) -> str:
        return "[DOCUMENT]\nTITLE: X\n" + "".join(
            f"\n[REQUIREMENT]\nUID: A-{n}\nRELATIONS:\n- TYPE: Parent\n  VALUE: {name}\n" for n, name in enumerate(parents))

    first = change(repo, {"x.sdoc": document("B-1", "B-2")})
    none = {"findings": []}
    found = review(first, FakeProvider(none, none, none), run_analysers=lambda _: []).findings
    assert len(found) == 2
    earlier = [replace(f, origin={"job": 1, "path": f.path, "line": f.line}) for f in found]
    # Another language does not make them new, and reviews from before had no key.
    second = replace(earlier[1], title="Etwas ganz anderes: B-2")
    assert _known_facts([replace(found[1], line=9)], [second], unchanged := Review("", "", "", 0, []))[0][0].origin == second.origin
    assert _known_facts([found[1]], [replace(earlier[1], key=())], unchanged)[0][0].origin == second.origin
    assert unchanged.fixed == []
    numbered = [replace(found[1], key=("missing-target", "A", f"B:{n}"), title=f"B:{n}") for n in (1, 2)]
    assert _known_facts([numbered[1]], [numbered[0]], Review("", "", "", 0, []))[1] == [numbered[1]]
    text = document("A-1", "B-2", "B-3").replace("TITLE: X\n", "TITLE: X\n\n[TEXT]\nSTATEMENT: T\n", 1)
    snapshot = Snapshot.open(repo, first.base, commit(repo, {"x.sdoc": text}), since=first.head)
    result = review(snapshot, FakeProvider(none, none, none), run_analysers=lambda _: [], earlier=earlier)
    assert [("B-2" in f.title, f.origin is None) for f in result.findings] == [(True, False), (False, True)]
    assert result.findings[0].line == found[1].line + 3
    assert ["B-1" in item.finding.title for item in result.fixed] == [True]


def test_second_pass_decides(repo: Path) -> None:
    """@relation(REV-004, scope=function)"""
    snapshot = change(repo, {"b.py": "a = 1\n"})
    provider = FakeProvider(
        {"findings": [finding(title="kept"), finding(), finding(title="wrong"), finding(title="forgotten"),
                      finding(title="no line", line=99), finding(title="no file", path="x.py")]},
        {"findings": []}, {"findings": []},
        {"decisions": [decision(1, "keep"), decision(2, "correct"), decision(3, "drop")]},
    )
    result = review(snapshot, provider, "Title")
    assert [(f.title, f.severity) for f in result.findings] == [("kept", "high"), ("New", "low")]
    assert {d.finding.title for d in result.dropped} == {"wrong", "forgotten", "no line", "no file"}
    assert result.verdict == "open"
    assert result.cost == pytest.approx(8.0)
    assert "no line" not in provider.prompts[3][2]


def test_second_search_knows_the_first_and_shares_its_cache(repo: Path) -> None:
    """@relation(REV-003, scope=function)"""
    snapshot = change(repo, {"b.py": "a = 1\n"})
    provider = FakeProvider(
        {"findings": [finding(title="one")]}, {"findings": [finding(title="two")]}, {"findings": []},
        {"decisions": [decision(1, "drop"), decision(2, "keep")]},
    )
    result = review(snapshot, provider)
    first, second, clean, check = provider.prompts
    assert first[:2] == second[:2] == clean[:2]
    assert '"two"' in clean[2]
    assert "SEQ-01" in second[2] and '"one"' in second[2]
    assert '"one"' in check[2] and '"two"' in check[2]
    assert [(f.title, f.search) for f in result.findings] == [("two", 2)]
    assert "Found by the second search." in output.markdown(result)


def test_principle_stands_before_the_title(repo: Path) -> None:
    """@relation(REV-101, scope=function)"""
    remark = finding(kind="clean_code", rule="CC-RED-01", severity="none", title="Twice")
    provider = FakeProvider({"findings": [finding()]}, {"findings": []}, {"findings": [remark, remark | {"title": "Thrice"}]},
                            {"decisions": [decision(1, "keep"), decision(2, "keep"), decision(3, "drop")]})
    steps: list[list[str]] = []
    result = review(change(repo, {"b.py": "a = 1\n"}), provider, on_progress=lambda progress: steps.append(progress.found))
    assert steps[-1] == ["T", "DRY: Twice"]
    text = output.markdown(result)
    assert "### DRY: Twice" in text
    assert "`b.py:1` DRY: Thrice: " in text


def test_search_for_clean_code_gives_no_defects(repo: Path) -> None:
    """@relation(REV-029, scope=function)"""
    provider = FakeProvider(
        {"findings": []}, {"findings": []},
        {"findings": [finding(title="defect"), finding(kind="clean_code", title="remark", severity="none")]},
        {"decisions": [decision(1, "keep")]},
    )
    result = review(change(repo, {"b.py": "a = 1\n"}), provider)
    assert [(f.title, f.severity) for f in result.findings] == [("remark", "none")]


def test_places_that_use_changed_names(repo: Path) -> None:
    """@relation(REV-003, scope=function)"""
    commit(repo, {"a.py": "def old_name(x):\n    return x\n\n\ndef inner(x):\n    y = x\n    return y\n",
                  "b.py": "old_name(1)\ninner(2)\n", "c.cpp": "int reading(int x)\n{\n    return x;\n}\n",
                  "d.cpp": "reading(1);\nx = readings;\n", "e\nf.py": "inner(3)\n"})
    snapshot = change(repo, {
        "a.py": "def new_name(x):\n    return x\n\n\ndef inner(x):\n    y = x + 1\n    return y\n",
        "c.cpp": "int reading(int x)\n{\n    return x + 1;\n}\n"})
    assert usages.text(usages.find(snapshot)) == [
        "old_name (removed or renamed, 1 places)", "  b.py:1: old_name(1)",
        "inner (changed, 1 places)", "  b.py:2: inner(2)",
        "reading (changed, 1 places)", "  d.cpp:1: reading(1);"]
    provider = FakeProvider(*[{"findings": []}] * 3)
    review(snapshot, provider)
    assert "  b.py:1: old_name(1)" in provider.prompts[0][1]


def test_common_names_are_not_listed(repo: Path) -> None:
    """@relation(REV-003, scope=function)"""
    commit(repo, {"b.py": "value()\n" * (usages.MANY + 1)})
    assert usages.find(change(repo, {"c.py": "def value():\n    pass\n"})) == []


@pytest.mark.parametrize(("line", "name"), [
    ("pub(crate) async fn can_flip(&self) -> bool {", "can_flip"), ("func (s *Store) Load(id int) {", "Load"),
    ("export default class Panel {", "Panel"), ("create or replace view load_daily as", "load_daily"),
    ("MAX_AGE: int = 3", "MAX_AGE"), ("std::string Meter::unitName(uint8_t vif) {", "unitName"),
    ("    let state = 1;", ""), ("return check(x)", ""), ("Function that adds", ""), ("a" * 9000 + " (", ""),
])
def test_names_in_several_languages(line: str, name: str) -> None:
    """@relation(REV-003, scope=function)"""
    assert usages._defined(line) == name


def test_crafted_line_does_not_stop_the_search():
    """Line and time grow together. An ambiguous pattern would need years here.

    @relation(REV-003, scope=function)
    """
    assert usages._defined("0<" + ">\t0<" * 70) == ""
    assert usages._defined("Map<K, List<Set<V>>>& Type::find(int a) {") == "find"


def test_clean_code_never_blocks_and_is_limited(repo: Path) -> None:
    """@relation(REV-029, scope=function)"""
    snapshot = change(repo, {"b.py": "a = 1\n"})
    provider = FakeProvider(
        {"findings": [finding(kind="clean_code", severity="critical") for _ in range(7)]},
        {"findings": []}, {"findings": []},
        {"decisions": [decision(n, "correct", severity="high") for n in range(1, 8)]},
    )
    result = review(snapshot, provider)
    assert [f.severity for f in result.findings] == ["none"] * 5
    assert len(result.dropped) == 2
    assert result.verdict == "clear"


def test_no_counter_check_without_findings(repo: Path) -> None:
    """@relation(REV-004, scope=function)"""
    provider = FakeProvider(*[{"findings": []}] * 3)
    assert review(change(repo, {"b.py": "a = 1\n"}), provider).verdict == "clear"
    assert len(provider.prompts) == 3


def test_summary_by_sourcery_is_removed(repo: Path) -> None:
    """@relation(REV-023, scope=function)"""
    text = "Adds b.\n\n## Summary by Sourcery\n\nNew Features:\n- secret hint\n"
    assert clean_description(text) == "Adds b."
    assert clean_description(text + "\n### Details\n\nx\n\n## Acceptance criteria\n\ny") == (
        "Adds b.\n\n## Acceptance criteria\n\ny")
    provider = FakeProvider(*[{"findings": []}] * 3)
    review(change(repo, {"b.py": "a = 1\n"}), provider, text)
    assert "secret hint" not in provider.prompts[0][1]


def message(reason: str, *content: SimpleNamespace) -> SimpleNamespace:
    usage = SimpleNamespace(input_tokens=10, output_tokens=5, cache_creation_input_tokens=None,
                            cache_read_input_tokens=100)
    return SimpleNamespace(stop_reason=reason, content=list(content), usage=usage)


class FakeClient:
    def __init__(self, *messages: SimpleNamespace) -> None:
        self.waiting = list(messages)
        self.requests: list[dict] = []
        self.messages = self

    def stream(self, **request: object) -> FakeClient:
        self.requests.append(json.loads(json.dumps(request, default=vars)))
        return self

    def __enter__(self) -> Self:
        return self

    def __exit__(self, *_: object) -> None:
        return None

    def get_final_message(self) -> SimpleNamespace:
        return self.waiting.pop(0)


TEXT = SimpleNamespace(type="text", text='{"a": 1}')


def test_provider_runs_tools_and_counts_every_call() -> None:
    """@relation(REV-014, scope=function)"""
    call = SimpleNamespace(type="tool_use", id="1", name="echo", input={"x": "y"})
    wrong = SimpleNamespace(type="tool_use", id="2", name="nothing", input={})
    client = FakeClient(message("tool_use", call, wrong), message("end_turn", TEXT))
    tools = [Tool("echo", "", {}, lambda given: given["x"])]
    answer = AnthropicProvider("claude-sonnet-5-6", client=client).ask("s", "m", "t", tools, {})
    assert answer.data == {"a": 1}
    assert answer.usage == Usage(20, 10, 0, 200, 2)
    results = client.requests[1]["messages"][-1]["content"]
    assert [(r["content"], r["is_error"]) for r in results] == [("y", False), ("KeyError: 'nothing'", True)]


def test_the_provider_asks_before_every_request() -> None:
    """@relation(REV-076, scope=function)"""

    def stop() -> None:
        raise InterruptedError

    client = FakeClient(message("end_turn", TEXT))
    provider = AnthropicProvider("claude-sonnet-5-6", client=client)
    provider.before_request = stop
    with pytest.raises(InterruptedError):
        provider.ask("s", "m", "t", [], {})
    provider.before_request = lambda: None
    assert provider.ask("s", "m", "t", [], {}).data == {"a": 1}


@pytest.mark.parametrize("reason", ["refusal", "max_tokens"])
def test_incomplete_answer_is_an_error_with_its_cost(reason: str) -> None:
    """@relation(REV-025, scope=function)"""
    provider = AnthropicProvider("claude-sonnet-5-6", client=FakeClient(message(reason, TEXT)))
    with pytest.raises(ProviderError) as error:
        provider.ask("s", "m", "t", [], {})
    assert error.value.usage.calls == 1


def test_answer_against_the_schema_is_asked_for_once_more() -> None:
    """@relation(REV-025, scope=function)"""
    bad = message("schema_enforcement_failed")
    answer = AnthropicProvider("claude-sonnet-5-6", client=FakeClient(bad, message("end_turn", TEXT))).ask(
        "s", "m", "t", [], {})
    assert answer.usage.calls == 2
    with pytest.raises(ProviderError):
        AnthropicProvider("claude-sonnet-5-6", client=FakeClient(bad, bad)).ask("s", "m", "t", [], {})


def test_no_call_after_the_cost_limit() -> None:
    """@relation(REV-023, scope=function)"""
    call = SimpleNamespace(type="tool_use", id="1", name="echo", input={"x": "y"})
    client = FakeClient(message("tool_use", call), message("end_turn", TEXT))
    provider = AnthropicProvider("claude-sonnet-5-6", max_cost=0.00001, client=client)
    with pytest.raises(ProviderError, match="cost limit"):
        provider.ask("s", "m", "t", [Tool("echo", "", {}, lambda given: given["x"])], {})
    assert len(client.requests) == 1


def test_error_of_the_api_keeps_the_cost_so_far() -> None:
    """@relation(REV-025, scope=function)"""

    class Broken(FakeClient):
        def get_final_message(self) -> SimpleNamespace:
            if not self.waiting:
                raise anthropic.AnthropicError("connection lost")
            return super().get_final_message()

    call = SimpleNamespace(type="tool_use", id="1", name="echo", input={"x": "y"})
    provider = AnthropicProvider("claude-sonnet-5-6", client=Broken(message("tool_use", call)))
    with pytest.raises(ProviderError, match="connection lost") as error:
        provider.ask("s", "m", "t", [Tool("echo", "", {}, lambda given: given["x"])], {})
    assert error.value.usage.calls == 1


def test_model_without_price_is_refused() -> None:
    """@relation(PROP-003, scope=function)"""
    with pytest.raises(ValueError, match="no price"):
        AnthropicProvider("claude-unknown", client=FakeClient())


def test_dry_run_writes_files(
    repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """@relation(REV-023, scope=function)"""
    snapshot = change(repo, {"b.py": "a = 1\n"})
    provider = FakeProvider({"findings": [finding()]}, {"findings": []}, {"findings": []},
                            {"decisions": [decision(1, "keep")]})
    monkeypatch.setattr(cli, "AnthropicProvider", lambda *_: provider)
    out = tmp_path / "out"
    assert cli.main(["dry-run", "--repo", str(repo), "--base", snapshot.base, "--head", "HEAD",
                     "--output", str(out)]) == 0
    assert "### [high] T" in (out / "review.md").read_text(encoding="utf-8")
    assert json.loads((out / "review.json").read_text(encoding="utf-8"))["verdict"] == "open"
    provider.answers = [{"findings": []}] * 3
    assert cli.main(["dry-run", "--repo", str(repo), "--base", snapshot.base, "--head", "HEAD",
                     "--output", str(out / "review.md")]) == 2
    assert "The review cost 6.00 $" in capsys.readouterr().err
    assert cli.main(["dry-run", "--repo", str(repo), "--base", "nothing", "--head", "HEAD"]) == 2


def test_report_names_analysers_that_did_not_run(repo: Path) -> None:
    """@relation(REV-003, scope=function)"""
    result = review(change(repo, {"b.py": "a = 1\n"}), FakeProvider(*[{"findings": []}] * 3))
    result.reports = [analysers.Report("ruff", 1, "not installed")]
    assert "| ruff | 1 | not installed | 0 |" in output.markdown(result)
