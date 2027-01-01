"""The criteria of the OpenSSF, in a pull request and for a whole repository."""

from __future__ import annotations

from pathlib import Path
from typing import Any

import pytest
from test_review import (  # noqa: F401 (repo is a fixture)
    FakeProvider,
    change,
    commit,
    git,
    repo,
)
from test_service import NONE
from test_whole import Whole

from clawdigger import openssf, output, publish, texts
from clawdigger.review import Finding, Review, review
from clawdigger.settings import ReviewSettings, for_repository, installation
from clawdigger.snapshot import Entry, Snapshot, SnapshotError
from clawdigger.texts import Texts

ON = ReviewSettings(rules=("openssf",))
ELF = b"\x7fELF" + b"\0" * 60
CODEQL = "on: [push]\njobs:\n  a:\n    steps:\n      - uses: github/codeql-action/analyze@v3\n"
RELEASE = "on: [push]\njobs:\n  a:\n    steps:\n      - run: gh release create v1\n      - run: cosign sign-blob x\n"
GOOD = {
    "SECURITY.md": "Write to us.\n", "LICENSE": "MIT\n", "CONTRIBUTING.md": "Hello\n", "renovate.json": "{}\n",
    ".github/workflows/codeql.yml": CODEQL, ".github/workflows/release.yml": RELEASE,
    "fuzz/f.py": "import atheris\n",
}


def rules(snapshot: Snapshot) -> list[str]:
    return [problem.rule for problem in openssf.worsened(snapshot)]


def removed(repo: Path, *names: str) -> Snapshot:  # noqa: F811
    base = git(repo, "rev-parse", "HEAD")
    git(repo, "rm", "-q", *names)
    return Snapshot.open(repo, base, commit(repo, {}))


@pytest.mark.parametrize(("name", "rule"), list(zip(GOOD, [
    "security-policy", "license", "contributing", "updates", "sast", None, "fuzzing"], strict=True)))
def test_what_a_change_removes(repo: Path, name: str, rule: str | None) -> None:  # noqa: F811
    """Without any release there is nothing to sign. @relation(REV-134, scope=function)"""
    commit(repo, GOOD)
    found = openssf.worsened(removed(repo, name))
    assert [(problem.rule, problem.path) for problem in found] == ([(rule, name)] if rule else [])


def test_what_was_missing_before_or_only_moves_is_no_finding(repo: Path) -> None:  # noqa: F811
    """@relation(REV-134, scope=function)"""
    assert rules(change(repo, {"b.py": "b = 1\n"})) == []
    commit(repo, GOOD)
    git(repo, "mv", "SECURITY.md", ".github/SECURITY.md")
    git(repo, "mv", "renovate.json", ".github/renovate.json5")
    git(repo, "mv", ".github/workflows/codeql.yml", ".github/workflows/scan.yaml")
    assert rules(change(repo, {"LICENSE": "Apache\n"})) == []


@pytest.mark.parametrize(("text", "expected"), [
    (CODEQL.replace("steps:", "if: false\n    steps:"), ["sast"]),
    (CODEQL.replace("      - uses", "      - if: ${{ false }}\n        uses"), ["sast"]),
    (CODEQL.replace("[push]", "workflow_dispatch"), ["sast"]),
    (CODEQL.replace("[push]", "{workflow_dispatch: {}}"), ["sast"]),
    (CODEQL.replace("analyze", "upload-sarif"), ["sast"]),
    (CODEQL.replace("- uses: github/codeql-action/analyze@v3", "- run: |\n          # semgrep scan\n          true"), ["sast"]),
    (CODEQL.replace("- uses: github/codeql-action/analyze@v3", "- run: semgrep scan"), []),
    ("on: push\njobs: {a: {uses: o/r/.github/workflows/codeql.yml@v1}}\n", []),
    (CODEQL.replace("[push]", "{workflow_dispatch: {}, schedule: []}"), []),
])
def test_security_analysis_that_no_longer_runs(repo: Path, text: str, expected: list[str]) -> None:  # noqa: F811
    """@relation(REV-134, scope=function)"""
    commit(repo, GOOD)
    assert rules(change(repo, {".github/workflows/codeql.yml": text})) == expected


def test_release_without_signature(repo: Path) -> None:  # noqa: F811
    """@relation(REV-134, scope=function)"""
    commit(repo, GOOD)
    path = ".github/workflows/release.yml"
    assert rules(change(repo, {path: RELEASE.replace("cosign sign-blob x", "gpg --armor --detach-sign x")})) == []
    assert rules(change(repo, {path: RELEASE.replace("      - run: cosign sign-blob x\n", "")})) == ["signing"]


@pytest.mark.parametrize(("step", "signed"), [
    ("run: npm publish --provenance", True), ("run: npm publish --provenance=false", False),
    ("run: docker buildx build --provenance false .", False), ('run: x --attestations="false"', False),
    ("uses: pypa/gh-action-pypi-publish@v1", True),
    ("{uses: pypa/gh-action-pypi-publish@v1, with: {attestations: false}}", False),
    ("{uses: pypa/gh-action-pypi-publish@v1, with: {attestations: true}}", True),
])
def test_signature_that_is_switched_off(step: str, signed: bool) -> None:
    """@relation(REV-134, scope=function)"""
    text, _ = openssf.commands(f"on: push\njobs:\n  a:\n    steps:\n      - {step}\n".encode())
    assert bool(openssf._SIGNING.search(text)) is signed


def test_aliases_do_not_multiply_the_text() -> None:
    script = "x" * 10_000
    data = (f"jobs:\n  a:\n    steps:\n      - &s\n        run: &r {script}\n" + "      - *s\n      - run: *r\n" * 5000
            + "  b: &b {steps: [*s]}\n" + "".join(f"  c{n}: *b\n" for n in range(1000)))
    text, _ = openssf.commands(data.encode())
    assert len(text) < 2 * len(script)


def test_large_program_without_an_ending(repo: Path) -> None:  # noqa: F811
    """@relation(REV-134, scope=function)"""
    base = git(repo, "rev-parse", "HEAD")
    (repo / "tool").write_bytes(ELF + b"\0" * 25_000_000)
    assert rules(Snapshot.open(repo, base, commit(repo, {}))) == ["binaries"]


def test_file_that_cannot_be_read_is_an_error(repo: Path) -> None:  # noqa: F811
    shown = Snapshot.whole(repo, "HEAD")
    assert shown.beginning("a.py", 6) == b"import"
    shown.tree["gone"] = Entry("100644", 5)
    with pytest.raises(SnapshotError, match="gone"):
        shown.beginning("gone", 6)


def test_long_lists_are_cut_everywhere() -> None:
    """@relation(REV-135, scope=function)"""
    one = openssf.Criterion("fuzzing", "met", "", tuple(f"f{n}" for n in range(12)))
    text = output.markdown(Review("m", "a", "b", 0, [], criteria=[one]))
    assert "f9, 2 more |" in text
    assert "`f9`, 2 more |" in publish._criteria([vars(one)], Texts("English"))


def test_new_programs(repo: Path) -> None:  # noqa: F811
    """Text with such an ending, pictures, moved and ignored programs do not count. @relation(REV-134, scope=function)"""
    (repo / "old.so").write_bytes(ELF + b"old" * 50)
    base = commit(repo, {})
    git(repo, "mv", "old.so", "moved.so")
    (repo / "data").mkdir()
    files = {"tool": ELF, "x.exe": b"MZ" + b"\0" * 58 + b"\x40\0\0\0PE\0\0", "y.jar": b"PK\3\4\0\0", "parts.lib": b"text\n",
             "MZ": b"MZ is text", "a.png": b"\x89PNG\0", "data/z.pyc": b"\0\1", "empty.o": b""}
    for name, data in files.items():
        (repo / name).write_bytes(data)
    (repo / "link.so").symlink_to("tool")
    shown = Snapshot.open(repo, base, commit(repo, {}), ("data/**",))
    assert [(problem.rule, problem.path) for problem in openssf.worsened(shown)] == [
        ("binaries", "tool"), ("binaries", "x.exe"), ("binaries", "y.jar")]


def test_checked_gradle_wrapper_is_fine(repo: Path) -> None:  # noqa: F811
    (repo / "gradle-wrapper.jar").write_bytes(b"PK\3\4\0")
    base = git(repo, "rev-parse", "HEAD")
    assert rules(Snapshot.open(repo, base, commit(repo, {}))) == ["binaries"]
    head = commit(repo, {".github/workflows/a.yml": CODEQL.replace("github/codeql-action/analyze", "gradle/actions/wrapper-validation")})
    assert rules(Snapshot.open(repo, base, head)) == []


@pytest.mark.parametrize(("name", "expected"), [
    ("LICENSE-MIT", True), ("licence.txt", True), ("COPYING", True), ("LICENSES/MIT.txt", True), ("Apache-2.0-LICENSE.md", True),
    ("license.py", False), ("sub/LICENSE", False), ("third-party-licenses.txt", False), ("README.md", False),
])
def test_names_of_licenses(name: str, expected: bool) -> None:
    assert openssf._is_license(name) is expected


@pytest.mark.parametrize("data", [b"", b"a: [", b"- x\n", b"on:\n  ? [a]\n  : b\njobs: {? [x] : y, b: 1, c: {steps: 3}}\n",
                                  b"jobs: &a {b: *a}\n", b"[" * 5000])
def test_strange_workflows(data: bytes) -> None:
    openssf.commands(data)


def test_review_reports_until_it_is_back(repo: Path) -> None:  # noqa: F811
    """Once, without the model, also after a push, and only if it is switched on. @relation(REV-134, scope=function)"""
    commit(repo, GOOD)
    shown = removed(repo, ".github/workflows/codeql.yml")
    assert review(shown, FakeProvider(*[NONE] * 3), settings=ReviewSettings(rules=()), run_analysers=lambda _: []).findings == []
    first = review(shown, FakeProvider(*[NONE] * 3), settings=ON, run_analysers=lambda _: [])
    (found,) = first.findings
    assert (found.rule, found.severity, found.line, found.search, first.verdict) == ("sast", "medium", 0, 0, "open")
    assert "`.github/workflows/codeql.yml` (sast)" in output.markdown(first)
    stands = Finding.stored(output.data(first)["findings"][0] | {"origin": {"job": 1, "number": 0}})

    def again(files: dict[str, str]) -> Review:
        pushed = Snapshot.open(repo, shown.base, commit(repo, files), since=shown.head)
        return review(pushed, FakeProvider(NONE, NONE), settings=ON, run_analysers=lambda _: [], earlier=[stands])

    second = again({"b.py": "b = 1\n"})
    assert [finding.origin for finding in second.findings] == [stands.origin]
    third = again({".github/workflows/codeql.yml": CODEQL})
    assert (third.findings, [fixed.finding.rule for fixed in third.fixed]) == ([], ["sast"])


def test_rules_for_the_model_are_on_by_default(repo: Path) -> None:  # noqa: F811
    """@relation(REV-134, scope=function)"""
    def prompt(name: str, text: str) -> str:
        provider = FakeProvider(*[NONE] * 3)
        settings = for_repository(installation("github: {app_id: 1, private_key_file: k}\nrepositories: [a/b]\n"), text)
        review(change(repo, {name: f"{name} {text}\n"}), provider, settings=settings, run_analysers=lambda _: [])
        return provider.prompts[0][0]

    assert "OSSF-01" in prompt("a.yml", "rules: [openssf]\n")
    assert "OSSF-01" in prompt("LICENSE", "")
    assert "OSSF-01" not in prompt("a.c", "") + prompt("b.yml", "rules: []\n") + prompt("c.yml", "rules: [embedded]\n")


def test_deleted_file_gets_a_comment_without_a_broken_link() -> None:
    """@relation(REV-134, scope=function)"""
    found: dict[str, Any] = {"kind": "defect", "rule": "sast", "severity": "medium", "path": "x y.yml", "line": 0, "title": "Gone",
                             "text": "Gone", "analyser": "OpenSSF", "search": 0, "origin": None, "security": False}
    data = {"findings": [found], "head": "c" * 40}
    (remark,) = publish.file_remarks(data, 1, {"x y.yml": set()}, [], 0, "https://github.com/a/b", Texts("English"))
    assert (remark.path, remark.line) == ("x y.yml", 0)
    assert "Gone" in remark.text and "/blob/" not in remark.text and "line 0" not in remark.text
    text = publish.overview(data, [publish.Entry(found, "new")], "https://github.com/a/b/pull/1", Texts("English"))
    assert "`x y.yml`\n" in text and "line 0" not in text


def table(folder: Path, head: str) -> dict[str, tuple[str, str, tuple[str, ...]]]:
    shown = Snapshot.whole(folder, head)
    return {one.name: (one.state, one.note, one.files) for one in openssf.criteria(shown)}


def test_table_for_a_whole_repository(repo: Path) -> None:  # noqa: F811
    """@relation(REV-135, scope=function)"""
    found = table(repo, "HEAD")
    assert list(found) == list(openssf.NAMES)
    assert {name for name, row in found.items() if row[0] == "unknown"} == {"sast", "signing", "branches"}
    assert {name for name, row in found.items() if row[0] == "met"} == {"binaries"}
    (repo / "tool").write_bytes(ELF)
    found = table(repo, commit(repo, GOOD))
    assert found.pop("branches")[0] == "unknown"
    assert found.pop("binaries") == ("missing", "binaries", ("tool",))
    assert {row[0] for row in found.values()} == {"met"}
    assert found["sast"][2] == (".github/workflows/codeql.yml",)
    unsigned = table(repo, commit(repo, {".github/workflows/release.yml": RELEASE.replace("cosign", "true")}))
    assert unsigned["signing"][:2] == ("missing", "signing")


@pytest.mark.parametrize("on", [True, False])
def test_table_stands_in_the_issue_and_on_the_web_page(tmp_path: Path, on: bool) -> None:
    """It is no finding. @relation(REV-135, scope=function)"""
    world = Whole(tmp_path)
    commit(world.origin, {".clawdigger.yml": f"language: German\nrules: [{'openssf' if on else ''}]\n", "SECURITY.md": "x\n"})
    world.order("standard")
    world.answers = [NONE] * 9
    world.order(f"start {world.job().id}")
    world.work()
    data = world.data()
    assert (data["findings"], data["verdict"], len(data["criteria"])) == ([], "clear", len(openssf.NAMES) if on else 0)
    text = world.issues[-1][1]
    assert ("| Sicherheitsrichtlinie | ✅ erfüllt | `SECURITY.md` |" in text) is on
    assert ("| Lizenz | ❌ fehlt | Eine Datei LICENSE" in text) is on


def test_every_text_has_a_german_one() -> None:
    shown = {*openssf.NAMES.values(), *openssf.STATES.values(), *openssf.NOTES.values(), openssf.PROGRAM,
             *(text for text, _severity in openssf.LOST.values())}
    assert shown <= set(texts._GERMAN)
