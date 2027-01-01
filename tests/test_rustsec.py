"""Tests for the comparison of Cargo.lock with the list of known vulnerabilities. @relation(REV-078, scope=file)"""

from __future__ import annotations

import http.client
import io
import json
import tarfile
import threading
import time
from functools import partial
from pathlib import Path
from typing import Any

import pytest
from test_commands import Talk
from test_publish import GUIDE
from test_review import change, repo  # noqa: F401
from test_service import World, commit, decision, finding, review_of
from test_whole import NONE, Whole

from clawdigger import analysers, checkers, lists, publish, rustsec, texts
from clawdigger.review import Finding, Review, _add_vulnerabilities
from clawdigger.snapshot import Snapshot
from clawdigger.texts import Texts
from clawdigger.vulnerabilities import TEXTS, Vulnerabilities

SOURCE = 'source = "registry+https://github.com/rust-lang/crates.io-index"\n'


def lock(*packages: tuple[str, str], source: str = SOURCE) -> str:
    return "version = 4\n" + "".join(f'\n[[package]]\nname = "{name}"\nversion = "{version}"\n{source}'
                                     for name, version in packages)


def entry(package: str = "time", number: int = 1, versions: str = 'patched = [">= 0.2.23"]', more: str = "",
          rest: str = "") -> str:
    return (f'```toml\n[advisory]\nid = "RUSTSEC-2020-{number:04}"\npackage = "{package}"\n{more}\n'
            f"[versions]\n{versions}\n{rest}```\n\n# Segfault in {package}\n\nText\n")


def archive(*entries: str) -> bytes:
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w:gz") as target:
        for number, text in enumerate(entries):
            member = tarfile.TarInfo(f"advisory-db-main/crates/x/{number}.md")
            member.size = len(text.encode())
            target.addfile(member, io.BytesIO(text.encode()))
    return raw.getvalue()


class Server:
    """Sends the list only to those who do not have it yet."""

    def __init__(self, data: bytes) -> None:
        self.data, self.mark = data, "one"
        self.asked: list[str] = []
        self.down = False

    def __call__(self, _source: lists.Source, mark: str) -> tuple[bytes | None, str]:
        self.asked.append(mark)
        if self.down:
            raise lists.ListError("no answer")
        return (None, mark) if mark == self.mark else (self.data, self.mark)


@pytest.mark.parametrize(("version", "wanted", "fits"), [
    ("1.2.3", ">= 1.2.3", True), ("1.2.3", "> 1.2.3", False), ("1.2.3", "<1.10", True), ("1.2.3", "<= 1.2.2", False),
    ("1.5.0", ">= 1.2, < 1.5", False), ("1.4.9", ">= 1.2, < 1.5", True),
    ("1.9.0", "^1.2.3", True), ("2.0.0", "^1.2.3", False), ("0.2.9", "^0.2.3", True), ("0.3.0", "^0.2.3", False),
    ("0.0.3", "^0.0.3", True), ("0.0.4", "^0.0.3", False), ("0.0.9", "^0.0", True), ("0.9.0", "^0", True),
    ("1.2.9", "~1.2.3", True), ("1.3.0", "~1.2.3", False), ("1.9.0", "1.2.3", True),  # without a sign like "^"
    ("1.2.3", "=1.2.3", True), ("1.2.4", "= 1.2.3", False), ("1.2.4", "=1.2", True), ("1.3.0", "=1.2", False),
    ("1.0.0-rc.1", ">= 1.0.0", False), ("1.0.0-rc.10", "> 1.0.0-rc.9", True), ("2.0.0-rc.1", "^1.0", False),
    ("1.0.0+build", "=1.0.0", True),
])
def test_requirements_of_versions(version: str, wanted: str, fits: bool) -> None:
    assert rustsec.matches(version, wanted) == fits


def test_list() -> None:
    found = rustsec.read(archive(
        entry(), entry(number=2, more='withdrawn = "2021-01-01"'), entry(number=3, more='informational = "unmaintained"'),
        entry("b", 4, "patched = []", 'informational = "unsound"\naliases = ["CVE-1"]', '[affected]\nos = ["windows"]\n'),
        entry(number=5, versions='patched = ["soon"]'), "no entry"))
    assert found == {
        "time": [rustsec.Advisory("RUSTSEC-2020-0001", "Segfault in time", (">= 0.2.23",))],
        "b": [rustsec.Advisory("RUSTSEC-2020-0004", "Segfault in b", (), (), True, ("windows",), ("CVE-1",))]}
    for broken in (b"", b"no archive", archive(entry())[:60], archive("no entry")):
        with pytest.raises(ValueError, match="the list"):
            rustsec.read(broken)


def test_every_tool_has_a_folder_for_its_list(tmp_path: Path) -> None:
    """@relation(REV-079, scope=function)"""
    server = Server(b"one")

    def check(data: bytes) -> None:
        if data == b"broken":
            raise ValueError("broken")

    sources = {name: lists.Source(f"https://example.org/{name}", 100, check) for name in ("a", "b")}
    known = lists.Lists(tmp_path, server, sources)
    assert [known.refresh("a"), known.refresh("a"), known.refresh("b")] == ["", "", ""]
    assert server.asked == ["", "one", ""]
    assert sorted(path.relative_to(tmp_path).as_posix() for path in tmp_path.rglob("*") if path.is_file()) == [
        "a/etag", "a/list", "b/etag", "b/list"]
    server.data, server.mark = b"broken", "two"
    assert len(known.refresh("a")) == 10  # the day of the last good one
    assert (tmp_path / "a" / "list").read_bytes() == b"one"
    server.data = b"two"
    assert (known.refresh("a"), (tmp_path / "a" / "list").read_bytes()) == ("", b"two")
    server.down = True
    assert len(lists.Lists(tmp_path, server, sources).refresh("a")) == 10
    (tmp_path / "file").write_text("")
    for folder, reason in ((tmp_path / "new", "no answer"), (tmp_path / "file", "no answer")):
        with pytest.raises(lists.ListError, match=reason):
            lists.Lists(folder, server, sources).refresh("a")
    server.down = False
    with pytest.raises(lists.ListError, match="volume lists"):
        lists.Lists(tmp_path / "file", server, sources).refresh("a")


def test_packages_with_the_line_of_their_version() -> None:
    text = lock(("time", "0.1.43"), ("time", "0.3.47")) + '\n[[package]]\nname = "own"\nversion = "0.1.0"\n'
    assert rustsec.packages(text.encode()) == {("time", "0.1.43"): 5, ("time", "0.3.47"): 10}
    assert rustsec.packages(lock(("a", "1.0.0"), source='source = "git+https://example.org/a"\n').encode()) == {}
    for broken in (b"[[package", b"package = 1", b"package = [1]", b"\xff", b"#" * (rustsec.MAX_LOCK + 1),
                   lock(("a", "1")).replace('"1"', "1").encode()):
        with pytest.raises(ValueError, match="no lock file|too large"):
            rustsec.packages(broken)


@pytest.mark.parametrize(("written", "line"), [
    ('version="0.1.43"', 5), ("version = '0.1.43'  # note", 5), ('"version" = "0.1.43"', 1), ('version = "0.1.4\\u0033"', 1)])
def test_no_package_gets_lost_by_the_way_it_is_written(written: str, line: int) -> None:
    text = lock(("time", "0.1.43")).replace('version = "0.1.43"', written)
    assert rustsec.packages(text.encode()) == {("time", "0.1.43"): line}


def test_interrupted_answer_leaves_the_last_list(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-079, scope=function)"""
    class Broken(io.BytesIO):
        def read(self, *_: Any) -> bytes:
            raise http.client.IncompleteRead(b"")

    lists.Lists(tmp_path, Server(archive(entry()))).refresh("rustsec")
    monkeypatch.setattr("urllib.request.urlopen", lambda *_args, **_more: Broken())
    assert len(lists.Lists(tmp_path).refresh("rustsec")) == 10


def look(snapshot: Snapshot, server: Server, folder: Path, earlier: list[Finding] | None = None) -> Review:
    result = Review("m", snapshot.base, snapshot.head, 0, [])
    found = Vulnerabilities(lists.Lists(folder, server), partial(analysers.check_here, lists=folder))
    _add_vulnerabilities(snapshot, found, Texts("English"), result, earlier or [])
    return result


def test_pull_request_only_gets_what_it_brings(repo: Path, tmp_path: Path) -> None:  # noqa: F811
    """@relation(REV-121, scope=function)"""
    commit(repo, {"Cargo.lock": lock(("time", "0.1.43"))})
    server = Server(archive(entry(), entry("b", 2, "patched = []")))
    assert look(change(repo, {"a.rs": "fn a() {}\n"}), server, tmp_path / "lists").reports == []
    assert server.asked == []
    shown = change(repo, {"Cargo.lock": lock(("b", "1.0.0"), ("time", "0.1.43"))})
    result = look(shown, server, tmp_path / "lists")
    (found,) = result.findings
    assert (found.path, found.line, found.severity, found.analyser, found.search) == ("Cargo.lock", 5, "medium", "RustSec", 0)
    assert found.title == "`b` 1.0.0 has a known vulnerability: RUSTSEC-2020-0002, Segfault in b"
    assert found.text == "There is no fixed version yet."
    assert not publish.confidential(vars(found))  # everybody can read the list
    assert publish.confidential(vars(found) | {"search": 1, "security": True})  # only the model says that it is from there
    assert [(report.tool, report.files, report.state, len(report.messages)) for report in result.reports] == [
        ("RustSec", 1, "ran", 1)]
    known = Finding(**vars(found) | {"origin": {"job": 1}})
    assert look(shown, server, tmp_path / "lists", [known]).findings == [known]
    server.down = True
    old = look(shown, server, tmp_path / "lists", [known])
    assert (old.findings, old.reports[0].state[:23]) == ([known], "ran with the list of 20")
    failed = look(shown, server, tmp_path / "none", [known])
    assert (failed.findings, failed.fixed, failed.reports[0].state) == ([known], [], "failed: no answer")
    server.down = False
    fixed = look(change(repo, {"Cargo.lock": lock(("time", "0.1.43"))}), server, tmp_path / "lists", [known])
    assert (fixed.findings, [item.finding for item in fixed.fixed]) == ([], [known])


def test_unreadable_file_is_not_clean(repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:  # noqa: F811
    commit(repo, {"Cargo.lock": lock(("a", "1.0.0")), "x/Cargo.lock": lock(("a", "1.0.0"))})
    server = Server(archive(entry()))
    first = look(change(repo, {"x/Cargo.lock": lock(("time", "0.1.43"))}), server, tmp_path / "lists")
    known = [Finding(**vars(found) | {"origin": {"job": 1}}) for found in first.findings]
    broken = change(repo, {"x/Cargo.lock": "<<<<<<< a\n", "Cargo.lock": lock(("time", "0.1.43"))})
    result = look(broken, server, tmp_path / "lists", known)
    assert (len(known), result.fixed, result.reports[0].state) == (1, [], "ran, could not read x/Cargo.lock")
    assert [found.path for found in result.findings] == ["x/Cargo.lock", "Cargo.lock"]
    commit(repo, {"Cargo.lock": "<<<<<<< a\n"})  # nobody knows what was there before
    mended = change(repo, {"Cargo.lock": lock(("time", "0.1.43"))})
    assert [found.path for found in look(mended, server, tmp_path / "lists").findings] == ["Cargo.lock"]
    monkeypatch.setattr(analysers, "MAX_FILE", 10)
    assert look(mended, server, tmp_path / "lists").reports[0].state == "ran, could not read Cargo.lock"


def test_moved_file_brings_nothing_new(repo: Path, tmp_path: Path) -> None:  # noqa: F811
    text = lock(("time", "0.1.43"), ("a", "1.0.0"))
    commit(repo, {"old/Cargo.lock": text})
    (repo / "old" / "Cargo.lock").unlink()
    moved = change(repo, {"new/Cargo.lock": text})
    assert moved.tree.keys() >= {"new/Cargo.lock"} and "old/Cargo.lock" not in moved.tree
    assert look(moved, Server(archive(entry())), tmp_path / "lists").findings == []


def test_too_many_are_counted(repo: Path, tmp_path: Path) -> None:  # noqa: F811
    server = Server(archive(*(entry(number=number) for number in range(1, 26))))
    shown = change(repo, {"Cargo.lock": lock(("time", "0.1.43"))})
    result = look(shown, server, tmp_path / "lists")
    assert (len(result.findings), result.reports[0].state) == (20, "ran, 5 more are not listed")
    assert len(look(Snapshot.whole(repo, shown.head), server, tmp_path / "lists").findings) == 25


def test_review_of_a_pull_request(tmp_path: Path) -> None:
    """From the service on, also if only the packages change, which costs nothing."""
    world = World(tmp_path, "publish: [a/b]\n")
    board = Talk(world)
    server, folder = Server(archive(entry())), tmp_path / "lists"
    world.service._vulnerabilities = Vulnerabilities(  # type: ignore[attr-defined]
        lists.Lists(folder, server), partial(analysers.check_here, lists=folder))
    world.push(1, {"Cargo.lock": lock(("time", "0.1.43"))})
    world.round()
    data = review_of(world, 1)
    assert ([found["rule"] for found in data["findings"]], data["cost"], world.store.spent()) == (["RUSTSEC-2020-0001"], 0, [])
    assert "Only generated files or data are new." in board.guides[0].text
    board.say("@digger guide")  # about nothing that the model could describe
    world.round()
    assert any("Only generated files or data are new." in post.text for post in board.guides)
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [{"findings": [finding()]}, {"decisions": [decision(1, "keep")]}, GUIDE]
    world.round()
    data = review_of(world, 2)
    assert (sorted(found["analyser"] for found in data["findings"]), data["fixed"]) == (["", "RustSec"], [])
    world.push(1, {"Cargo.lock": lock(("time", "0.3.0"))})
    world.round()
    data = review_of(world, 3)
    assert [item["finding"]["analyser"] for item in data["fixed"]] == ["RustSec"]
    assert ([found["analyser"] for found in data["findings"]], data["cost"]) == ([""], 0)
    assert any(GUIDE["summary"] in post.text for post in board.guides)  # the last one, which costs nothing
    board.say("@digger guide")
    world.answers = [GUIDE | {"summary": "Again."}]
    world.round()
    assert any("Again." in post.text for post in board.guides)
    world.push(1, {"Cargo.lock": lock(("time", "0.3.1"))})
    world.round()
    assert world.states()[-1] == (1, "skipped")
    for files, reason in (({"uv.lock": "x\n"}, ""), ({"x/Cargo.lock": lock(("a", "1.0.0"))}, ", RustSec: ran"),
                          ({"x/Cargo.lock": "x"}, ", RustSec: ran, could not read x/Cargo.lock")):
        world.push(2, files)
        world.round()
        job = world.store.jobs()[0]
        assert (job.state, job.reason) == ("skipped", "only generated or ignored files and data" + reason)


def test_failed_comparison_is_tried_again(tmp_path: Path) -> None:
    world, server = World(tmp_path), Server(archive(entry()))
    server.down = True
    world.service._vulnerabilities = Vulnerabilities(  # type: ignore[attr-defined]
        lists.Lists(tmp_path / "lists", server), partial(analysers.check_here, lists=tmp_path / "lists"))
    world.push(1, {"Cargo.lock": lock(("time", "0.1.43"))})
    world.round()
    job = world.store.jobs()[0]
    assert (job.state, job.reason) == ("waiting", "ComparisonError: the packages were not compared, RustSec: failed: no answer")
    server.down = False
    world.round()
    assert [found["rule"] for found in review_of(world, 1)["findings"]] == ["RUSTSEC-2020-0001"]


def test_whole_repository_is_compared_once(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr("clawdigger.whole.PART_LINES", 1)
    world = Whole(tmp_path)
    commit(world.origin, {"b.py": "b = 1\n", "x/Cargo.lock": lock(("time", "0.1.43"))})
    server = Server(archive(entry()))
    service: Any = world.service
    folder = world.settings.data / "lists"
    service._vulnerabilities = Vulnerabilities(lists.Lists(folder, server), partial(analysers.check_here, lists=folder))
    world.order("standard")
    world.answers = [NONE] * 6
    world.order(f"start {world.job().id}")
    world.work()
    data = world.data()
    assert (data["parts"], server.asked) == ({"done": 2, "total": 2}, [""])
    assert [(found["path"], found["rule"]) for found in data["findings"]] == [("x/Cargo.lock", "RUSTSEC-2020-0001")]
    assert (len(world.issues), world.advisories) == (1, [])
    assert "Fixed in version" in json.dumps(world.issues)
    assert "Comparison with" not in json.dumps(world.issues)
    data["reports"][-1]["state"] = "ran with the list of 2026-12-01"
    assert "vulnerabilities, RustSec: ran with the list of 2026-12-01" in publish.whole_issue(data, "", "", "", Texts("English"))


def test_every_text_has_a_translation() -> None:
    assert set(TEXTS.values()) <= set(texts._GERMAN)


def test_container_of_the_analysers_reads_the_list(tmp_path: Path, repo: Path) -> None:  # noqa: F811
    """@relation(REV-079, scope=function)"""
    folder, socket = tmp_path / "lists", tmp_path / "s"
    threading.Thread(target=checkers.serve, args=(socket, folder), daemon=True).start()
    while not socket.is_socket():
        time.sleep(0.01)
    found = Vulnerabilities(lists.Lists(folder, Server(archive(entry()))), checkers.remote(socket))
    (result,) = found.find(change(repo, {"Cargo.lock": lock(("time", "0.1.43"))}))
    assert [(hit.path, hit.id, hit.fixed) for hit in result.hits] == [("Cargo.lock", "RUSTSEC-2020-0001", (">= 0.2.23",))]
    (folder / "rustsec" / "list").write_bytes(b"broken")
    (result,) = found.find(change(repo, {"Cargo.lock": lock(("time", "0.1.44"))}))
    assert (result.hits, result.complete) == ([], False)
    assert result.report.state.startswith("failed: exit code 2: the list cannot be read")
