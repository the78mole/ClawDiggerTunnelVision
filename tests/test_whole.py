"""Review of a whole repository, from the order on the web page to the result."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest
from test_commands import Talk
from test_kicad import R1, R2, schematic
from test_review import commit, decision, finding, git
from test_service import NONE, World, answer

from clawdigger import output, publish, whole
from clawdigger.control import Control
from clawdigger.platform import PlatformError
from clawdigger.provider import Answer, ProviderError, Usage
from clawdigger.review import Finding, Review, readable, review
from clawdigger.service import Service
from clawdigger.settings import ReviewSettings
from clawdigger.snapshot import Snapshot
from clawdigger.texts import Texts

KEEP = {"decisions": [decision(1, "keep")]}


class Whole(World):
    def __init__(self, folder: Path, config: str = "") -> None:
        super().__init__(folder, "publish: [a/b]\n" + config)
        self.settings.control.mkdir()
        self.talk = Talk(self)
        self.issues: list[tuple[str, str, str, int]] = []
        self.advisories: list[tuple[str, ...]] = []
        self.refuse: list[PlatformError] = []  # for advisories
        self.fail: list[PlatformError] = []  # for issues
        github: Any = self.github
        github.write_issue, github.write_advisory = self.write_issue, self.write_advisory
        self.control = Control(self.settings.control)

    def new_service(self) -> Service:
        return Service(self.settings, self.github, self.store, self.provider, lambda: self.now)  # type: ignore[arg-type]

    def write_issue(self, _repository: str, *issue: Any) -> int:
        if self.fail:
            raise self.fail.pop(0)
        self.issues.append(issue)
        return 12

    def write_advisory(self, _repository: str, *advisory: str) -> str:
        if self.refuse:
            raise self.refuse.pop(0)
        self.advisories.append(advisory)
        return "https://github.com/a/b/security/advisories/GHSA-1"

    def order(self, order: str) -> None:
        self.control.give_order("a/b", order)
        self.service.orders()
        assert self.control.order("a/b") == ""

    def work(self) -> None:
        while self.service.work():
            pass

    def job(self) -> Any:
        return self.store.latest_job("a/b", 0)

    def data(self) -> dict[str, Any]:
        row = self.store.review(self.job().id)
        assert row is not None
        return json.loads(row["data"])


@pytest.fixture
def world(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Whole:
    monkeypatch.setattr(whole, "PART_LINES", 2)
    world = Whole(tmp_path)
    commit(world.origin, {"b.py": "b = 1\nbb = 2\n", "c.csv": "1\n", "uv.lock": "x\n"})  # with a.py: two parts
    return world


def test_parts(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-120, scope=function)"""
    git(tmp_path, "init", "-q")
    (tmp_path / "bin").write_bytes(b"\0\1")
    head = commit(tmp_path, {"a.py": "1\n" * 5, "b/c ü.py": "1\n2", "b/d.py": "1\n", "big.txt": "x" * 500, "e.svg": "x\n",
                             "empty": "", "gen.py": "1\n"})
    monkeypatch.setattr(whole, "PART_LINES", 3)
    monkeypatch.setattr(whole, "MAX_FILE", 400)
    settings = ReviewSettings(ignore=("gen.py",))
    parts, left_out = whole.split(whole.snapshot(tmp_path, head, settings), settings)
    assert parts == [whole.Part(("a.py",), 5), whole.Part(("b/c ü.py", "b/d.py"), 3)]
    assert left_out == ["big.txt"]
    shown = whole.snapshot(tmp_path, head, settings, parts[1].files)
    assert shown.changed_lines == {"b/c ü.py": {1, 2}, "b/d.py": {1}}
    assert "a.py" not in shown.diff()
    assert "a.py" in shown.list()


def test_schematic_counts_as_it_is_described(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-061, scope=function)"""
    git(tmp_path, "init", "-q")
    drawing = schematic(R1, R2, *["(text \"same\")"] * 200)
    head = commit(tmp_path, {"a.kicad_sch": drawing, "b.kicad_sch": "(kicad_sch"})
    monkeypatch.setattr(whole, "MAX_FILE", 1500)
    assert len(drawing) > whole.MAX_FILE
    without, with_rules = ReviewSettings(), ReviewSettings(rules=("kicad",))
    assert whole.split(whole.snapshot(tmp_path, head, without), without)[1] == ["a.kicad_sch"]
    parts, left_out = whole.split(whole.snapshot(tmp_path, head, with_rules), with_rules)
    assert (parts[0].files, left_out) == (("a.kicad_sch", "b.kicad_sch"), [])
    change = readable(whole.snapshot(tmp_path, head, with_rules, parts[0].files), with_rules)
    assert parts[0].lines == change.size < 30
    assert "b.kicad_sch" in change.snapshot.diff()
    assert "a.kicad_sch" not in change.snapshot.diff()


def test_parts_use_the_additional_rules(tmp_path: Path) -> None:
    """@relation(REV-060, scope=function)"""
    world = Whole(tmp_path)
    commit(world.origin, {".clawdigger.yml": "rules: [arduino]\n", "x.ino": "int x;\n"})
    world.order("standard")
    world.answers = [NONE] * 9
    world.order(f"start {world.job().id}")
    world.work()
    reports = {report["tool"]: report["files"] for report in world.data()["reports"]}
    assert reports["cppcheck"] == 1


def test_nothing_starts_before_the_estimate_is_confirmed(world: Whole) -> None:
    """@relation(REV-052, scope=function)"""
    world.order("standard")
    job = world.job()
    assert (job.state, job.head, job.estimate > 1.0) == ("offered", git(world.origin, "rev-parse", "main"), True)
    world.round()
    assert world.models == []
    world.order("deep")  # another estimate replaces the first one
    assert [job.state for job in world.store.jobs()] == ["offered", "skipped"]
    world.order(f"start {job.id}")  # from a page that is out of date
    assert world.job().state == "offered"
    world.order(f"stop {world.job().id}")
    assert (world.job().state, world.store.open_whole("a/b")) == ("skipped", None)
    assert world.store.spent() == []


def test_whole_repository_is_reviewed_in_parts(world: Whole) -> None:
    """@relation(REV-052, REV-120, scope=function)"""
    world.order("deep")
    world.order(f"start {world.job().id}")
    world.answers = [{"findings": [finding(path="a.py")]}, NONE, NONE, KEEP,
                     {"findings": [finding(path="b.py", severity="low")]}, NONE, NONE, KEEP]
    world.service.work()
    assert (world.job().state, world.store.parts(world.job())["done"]) == ("waiting", 1)
    world.order("standard")  # one after the other
    assert len(world.store.jobs()) == 1
    world.work()
    data = world.data()
    assert [found["path"] for found in data["findings"]] == ["a.py", "b.py"]
    assert (data["parts"], data["verdict"], data["reviewed_lines"]) == ({"done": 2, "total": 2}, "open", 3)
    assert set(world.models) == {"claude-opus-5-6"}
    assert data["cost"] == pytest.approx(world.store.cost(world.job()))
    assert world.store.next_note(world.now) is None
    ((title, text, mark, _),) = world.issues
    assert title.startswith("ClawDigger: review of the whole repository, commit ")
    assert text.startswith(mark)
    assert f"[`a.py`, line 1](https://github.com/a/b/blob/{world.job().head}/a.py#L1)" in text
    assert text.index("`a.py`") < text.index("`b.py`")  # the worst first
    assert "security" not in text
    assert world.advisories == []
    assert world.store.checks("a/b") == []
    assert {(run.command, run.author) for run in world.store.runs("a/b")} == {("whole deep", "")}
    assert world.store.totals(0)["a/b"]["pulls"] == 0


HOLE = {"rule": "SEC-01", "severity": "low", "title": "Hole", "text": "Bad"}


def review_all(world: Whole, *findings: dict[str, Any]) -> None:
    world.order("standard")
    world.order(f"start {world.job().id}")
    keep = {"decisions": [decision(number, "keep") for number in range(1, len(findings) + 1)]}
    world.answers = [{"findings": list(findings)}, NONE, NONE, *([keep] if findings else []), NONE, NONE, NONE]
    world.work()


def test_estimate_learns_from_whole_repositories(world: Whole) -> None:
    """Also from batches, at the full price. Pull requests do not matter.

    @relation(REV-026, REV-052, scope=function)
    """
    review_all(world)
    model = world.job().model
    parts = world.store.earlier_parts(model)
    assert [lines for lines, _ in parts] == [2, 1]
    assert sum(dollars for _, dollars in parts) == pytest.approx(world.store.cost(world.job()))
    assert (world.store.earlier_reviews(model), world.store.earlier_parts("claude-opus-5-6")) == ([], [])
    saved = {"model": model, "cost": 1.0, "usage": {"saved": 1.0}}
    world.order("standard")
    job = world.job()
    before = job.estimate
    for number in (1, 2):
        world.store.keep_part(job, number, saved, world.now)
    assert world.store.earlier_parts(model)[:2] == [(2, 2.0), (1, 2.0)]
    world.store.finish(job, "done", "")
    world.order("standard")
    assert world.job().estimate > before


def test_security_holes_are_confidential(world: Whole) -> None:
    """@relation(REV-053, scope=function)"""
    world.fail = [PlatformError("no answer")]
    review_all(world, finding(path="a.py", title="Harmless"), finding(path="a.py", **HOLE))
    assert (len(world.advisories), len(world.issues)) == (1, 0)
    world.now += 301
    world.work()
    ((_, draft, mark, severity),), ((_, issue, _, _),) = world.advisories, world.issues  # the draft only once
    assert (draft.startswith(mark), severity) == (True, "low")
    assert ("Hole" in draft, "Harmless" in draft) == (True, False)
    assert ("Hole" in issue, "SEC-01" in issue, "Harmless" in issue) == (False, False, True)
    assert "Findings: 1." in issue
    assert "(https://github.com/a/b/security/advisories/GHSA-1)" in issue


def test_without_the_permission_holes_only_stand_on_the_web_page(world: Whole) -> None:
    """@relation(REV-053, scope=function)"""
    world.refuse = [PlatformError("no permission", 403)]
    review_all(world, finding(path="a.py", **HOLE))
    ((_, issue, _, _),) = world.issues
    assert "They only stand on the web page" in issue
    assert "Hole" not in issue
    assert tuple(world.store.whole_result(world.job())) [:3] == (12, "", "no permission")
    world.service.publish(world.job().id)  # after somebody has given the permission
    world.work()
    assert [number for *_, number in world.issues] == [0, 12]
    assert "GHSA-1" in world.issues[1][1]
    assert world.store.whole_result(world.job())["refused"] == ""


def stop_after_the_first_part(world: Whole, *findings: dict[str, Any]) -> Any:
    world.order("standard")
    job = world.job()
    world.order(f"start {job.id}")
    keep = {"decisions": [decision(number, "keep") for number in range(1, len(findings) + 1)]}
    world.answers = [{"findings": list(findings)}, NONE, NONE, *([keep] if findings else [])]
    world.service.work()
    world.order(f"stop {job.id}")
    world.work()
    return job


def test_stopped_review_goes_on_with_the_other_parts(world: Whole) -> None:
    """@relation(REV-103, scope=function)"""
    first = stop_after_the_first_part(world, finding(path="a.py", title="Harmless"), finding(path="a.py", **HOLE))
    assert "Only 1 of 2 parts were reviewed." in world.issues[0][1]
    commit(world.origin, {"b.py": "newer = 1\n"})
    world.order("continue")
    job = world.job()
    assert (job.state, job.head, job.deep) == ("offered", first.head, False)
    assert world.store.left_parts(job) == [(2, ("b.py",))]
    assert 0 < job.estimate < first.estimate
    world.order(f"stop {job.id}")  # somebody changes their mind, and can still continue later
    world.order("continue")
    job = world.job()
    world.order(f"start {job.id}")
    hole = HOLE | {"title": "Other hole"}
    world.answers = [{"findings": [finding(path="b.py", title="New"), finding(path="b.py", **hole)]}, NONE, NONE,
                     {"decisions": [decision(1, "keep"), decision(2, "keep")]}]
    world.work()
    assert world.answers == []
    data = world.data()
    assert (data["parts"], data["ended"], data["reviewed_lines"]) == ({"done": 2, "total": 2}, "", 3)
    assert {found["title"] for found in data["findings"]} == {"Harmless", "Hole", "New", "Other hole"}
    assert data["cost"] == pytest.approx(world.store.cost(first) + world.store.cost(job))
    (_, _, mark, number), (_, text, same, again) = world.issues
    assert (same, number, again) == (mark, 0, 12)
    assert ("Harmless" in text, "New" in text) == (True, True)
    assert ("were reviewed" in text, "Hole" in text, "Other hole" in text) == (False, False, False)
    assert [world.store.parts_of_all(one) for one in (first, job)] == [(1, 2), (2, 2)]
    # People may have changed the first draft. So the second one only has what is new.
    (_, old, *_), (_, new, *_) = world.advisories
    assert ("Other hole" in old, "Other hole" in new, "Hole" in new) == (False, True, False)
    assert "private drafts of security advisories: [1](" in text
    assert world.store.unfinished_whole("a/b") is None
    world.order("continue")  # from a page that is out of date
    assert world.job().id == job.id


def test_review_can_be_continued_more_than_once(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-103, scope=function)"""
    monkeypatch.setattr(whole, "PART_LINES", 1)
    world = Whole(tmp_path)
    commit(world.origin, {"b.py": "b = 1\n", "c.py": "c = 1\n"})
    first = stop_after_the_first_part(world)
    world.fail = [PlatformError("no answer")]
    world.order("continue")
    second = world.job()
    world.order(f"start {second.id}")
    world.answers = [NONE] * 3
    world.service.work()
    world.order(f"stop {second.id}")
    world.work()
    assert world.data()["parts"] == {"done": 2, "total": 3}
    world.order("continue")
    world.order(f"start {world.job().id}")
    world.answers = [NONE] * 3
    world.work()
    assert world.data()["parts"] == {"done": 3, "total": 3}
    assert [job.id for job in world.store.continued(world.job())] == [first.id, second.id]
    written = len(world.issues)
    world.now += 301
    world.work()  # the second result was held up, and must not replace the last one now
    assert (len(world.issues), {mark for _, _, mark, _ in world.issues}) == (written, {world.issues[0][2]})


def test_drafts_that_github_refuses_stay_on_the_web_page(world: Whole) -> None:
    """@relation(REV-103, REV-053, scope=function)"""
    world.refuse = [PlatformError("no permission", 403)]
    stop_after_the_first_part(world, finding(path="a.py", **HOLE))
    world.order("continue")
    world.order(f"start {world.job().id}")
    world.answers = [NONE] * 3
    world.work()
    ((_, draft, *_),) = world.advisories  # with the permission, the earlier finding gets its draft, too
    assert "Hole" in draft


def test_second_draft_is_refused(world: Whole) -> None:
    """@relation(REV-103, REV-053, scope=function)"""
    stop_after_the_first_part(world, finding(path="a.py", **HOLE))
    assert "GHSA-1" in world.issues[0][1]
    world.refuse = [PlatformError("no permission", 403)]
    world.order("continue")
    world.order(f"start {world.job().id}")
    world.answers = [{"findings": [finding(path="b.py", **HOLE | {"title": "Other hole"})]}, NONE, NONE, KEEP]
    world.work()
    assert len(world.advisories) == 1
    assert "They only stand on the web page" in world.issues[1][1]


def test_finding_that_becomes_confidential_gets_a_draft(world: Whole) -> None:
    """The first draft does not have it, as it was harmless then.

    @relation(REV-103, REV-053, scope=function)
    """
    first = stop_after_the_first_part(world, finding(path="a.py", title="Harmless"), finding(path="a.py", **HOLE))
    world.order("continue")
    job = world.job()
    world.order(f"start {job.id}")
    world.answers = [NONE] * 3
    while world.store.review(job.id) is None:
        world.service.work()
    row = world.store.review(job.id)
    assert row
    data = json.loads(row["data"])
    for found in data["findings"]:
        found["security"] = True
    world.store.keep_review(job, row["model"], row["lines"], row["dollars"], data, row["text"], world.now)
    world.service.publish(job.id)
    world.work()
    assert world.store.whole_result(first)["advisory"]
    new = world.advisories[-1][1]
    assert ("Harmless" in new, "Hole" in new) == (True, False)


def test_draft_that_fails_for_now_holds_back_the_issue(world: Whole) -> None:
    """@relation(REV-053, scope=function)"""
    world.refuse = [PlatformError("too many requests", 429)]
    review_all(world, finding(path="a.py", **HOLE))
    assert world.issues == []
    world.now += 301
    world.work()
    assert "GHSA-1" in world.issues[0][1]


def test_only_repositories_in_publish_get_an_issue(world: Whole) -> None:
    """@relation(REV-053, scope=function)"""
    object.__setattr__(world.settings, "publish", ())
    review_all(world)
    assert (world.job().state, world.issues) == ("done", [])


@pytest.mark.parametrize(("more", "secret"), [
    ({}, False), ({"severity": "critical"}, True), ({"rule": "SEC-10", "severity": "low"}, True), ({"rule": "S608"}, True),
    ({"rule": "SEQ-01"}, False), ({"analyser": "zizmor"}, True), ({"text": "An attacker can read it."}, True),
    ({"security": True, "text": "Ein Angreifer liest alles."}, True), ({"rule": "ERR-05"}, True),
    ({"text": "The check can be bypassed."}, True), ({"kind": "clean_code", "severity": "none", "text": "the secret is named twice"}, False)])
def test_what_is_confidential(more: dict[str, Any], secret: bool) -> None:
    """@relation(REV-053, scope=function)"""
    found = {"kind": "defect", "rule": "COR-01", "severity": "high", "title": "T", "text": "Text", "analyser": ""} | more
    assert publish.confidential(found) is secret


def test_issue_has_a_limit(world: Whole) -> None:
    """@relation(REV-053, scope=function)"""
    review_all(world)
    many = [finding(path=f"a{number}.py", text="<" * 3000) | {"kind": "defect", "analyser": "", "search": 1}
            for number in range(20)]
    data = world.data() | {"findings": many, "left_out": [f"b{number}" for number in range(12)]}
    text = publish.whole_issue(data, "<!-- m -->", "", "https://github.com/a/b", Texts("English"))
    assert len(text) < 65_536
    assert "The rest is cut off." in text
    assert "`b9`, 2 more" in text
    assert text.endswith("</sub>")


def test_pull_requests_come_first(world: Whole) -> None:
    """@relation(REV-120, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.push(1, {"d.py": "d = 1\n"})
    world.service.poll()
    world.now += 600
    world.answers = [NONE, NONE, NONE]
    world.service.work()
    assert world.states() == [(0, "waiting"), (1, "done")]


def test_stop_keeps_what_is_finished(world: Whole) -> None:
    """@relation(REV-120, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.answers = [NONE, NONE, NONE]
    world.service.work()
    world.order(f"stop {world.job().id}")
    world.work()
    assert (world.job().state, world.data()["parts"]) == ("done", {"done": 1, "total": 2})
    assert world.data()["ended"] == "stopped on the web page"
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.order(f"stop {world.job().id}")
    world.work()
    assert (world.job().state, world.job().reason) == ("skipped", "stopped on the web page")


def test_stop_still_finishes_a_part_that_waits_for_its_next_attempt(world: Whole) -> None:
    """@relation(REV-120, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.answers = [NONE, ProviderError("down", Usage())]
    world.service.work()
    assert world.job().state == "waiting"
    world.order(f"stop {world.job().id}")
    world.work()
    assert world.job().state == "waiting"  # not before the time of the next attempt
    world.now += 30_000
    world.answers = [NONE, NONE]
    world.work()
    assert (world.job().state, world.data()["parts"]) == ("done", {"done": 1, "total": 2})


def test_stop_during_the_first_call_of_a_part_still_finishes_it(world: Whole) -> None:
    """@relation(REV-120, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.store.next_job(world.now)
    assert world.job().state == "running"
    world.order(f"stop {world.job().id}")
    part = world.store.next_part(world.job())
    assert part is not None
    world.store.keep_part(world.job(), part["number"], {}, world.now)
    assert world.store.next_part(world.job()) is None


@pytest.mark.parametrize("finished", [0, 1])
@pytest.mark.parametrize("fails", [False, True])
def test_stop_during_the_fetch_begins_nothing(world: Whole, monkeypatch: pytest.MonkeyPatch, finished: int, fails: bool) -> None:
    """@relation(REV-052, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.answers = [NONE, NONE, NONE] * finished
    for _ in range(finished):
        world.service.work()
    fetch, asked = world.service._fetch, len(world.models)

    def stopped(job: Any) -> Path:
        monkeypatch.setattr(world.service, "_fetch", fetch)
        world.order(f"stop {job.id}")
        if fails:
            raise PlatformError("not there for now", 502)
        return fetch(job)

    monkeypatch.setattr(world.service, "_fetch", stopped)
    world.service.work()
    world.now += 3600
    world.work()
    assert len(world.models) == asked
    assert world.job().state == ("done" if finished else "skipped")
    assert world.store.parts(world.job())["done"] == finished


def test_counter_check_can_add_the_mark_for_a_hole(world: Whole) -> None:
    """@relation(REV-053, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id}")
    marks = {"decisions": [decision(1, "keep", security=True), decision(2, "keep", security=False)]}
    world.answers = [{"findings": [finding(path="a.py", title="Lücke", security=False),
                                   finding(path="a.py", title="Weitere", security=True)]}, NONE, NONE, marks, NONE, NONE, NONE]
    world.work()
    assert [found["security"] for found in world.data()["findings"]] == [True, True]
    assert "Lücke" not in world.issues[0][1]


def test_orders_wait_if_they_cannot_be_removed(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """Otherwise every look would make a new estimate. @relation(REV-052, scope=function)"""
    monkeypatch.setattr(Control, "possible", False)
    world.control.give_order("a/b", "standard")
    for _ in range(3):
        world.service.orders()
    assert world.store.jobs() == []


def test_only_other_parts_can_repeat_a_finding(tmp_path: Path) -> None:
    """@relation(REV-120, scope=function)"""
    git(tmp_path, "init", "-q")
    head = commit(tmp_path, {"a.py": "a = 1\n"})
    shown = whole.snapshot(tmp_path, head, ReviewSettings())

    def part(*titles: str) -> dict[str, Any]:
        found = [Finding(**finding(path="a.py", title=title), security=title == "Three") for title in titles]
        return output.data(Review("m", shown.base, head, 1, findings=found, reports=[]))

    result = whole.combine([part("One", "Two"), part("Three")], shown, ReviewSettings(), Texts("English"))
    assert [(found.title, found.security) for found in result.findings] == [("One", True), ("Two", False)]
    assert [dropped.finding.title for dropped in result.dropped] == ["Three"]


def test_failure_in_a_part_keeps_the_others(world: Whole) -> None:
    """@relation(REV-120, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.answers = [NONE, NONE, NONE, NONE, *[ProviderError("down", Usage()) for _ in range(5)]]
    for _ in range(6):
        world.work()
        world.now += 30_000
    assert world.answers == []
    assert world.data()["ended"] == "ProviderError: down"
    assert (world.job().state, world.data()["parts"]) == ("done", {"done": 1, "total": 2})


def test_limits_hold_between_parts(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-120, scope=function)"""
    monkeypatch.setattr(whole, "PART_LINES", 2)
    world = Whole(tmp_path, "limits: {five_hours: 1}\n")
    commit(world.origin, {"b.py": "b = 1\nbb = 2\n"})
    world.order("standard")
    world.order(f"start {world.job().id}")
    world.answers = [NONE, NONE, NONE]
    world.work()
    assert world.job().state == "waiting"
    assert "are left (5 hours)" in world.job().reason
    world.now = world.job().ready_at + 1
    world.control.pause("a/b")
    world.work()
    assert (world.job().state, world.job().reason) == ("waiting", "the repository is paused")
    world.control.end_pause("a/b")
    world.now += 601
    world.answers = [NONE, NONE, NONE]
    world.work()
    assert world.job().state == "done"


def test_order_that_fails_is_shown(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-052, scope=function)"""
    def fail(_repository: str) -> str:
        raise PlatformError("no access", 404)

    monkeypatch.setattr(world.github, "default_commit", fail, raising=False)
    world.order("deep")
    assert (world.job().state, world.job().reason) == ("failed", "PlatformError: no access")


def test_requirements_are_checked_once(tmp_path: Path) -> None:
    """@relation(REV-120, scope=function)"""
    git(tmp_path, "init", "-q")
    text = "[DOCUMENT]\nTITLE: T\n\n" + "".join(
        f"[REQUIREMENT]\nUID: R-{n}\nSTATEMENT: x\nRELATIONS:\n- TYPE: Parent\n  VALUE: X-{n}\n\n" for n in (1, 2))
    head = commit(tmp_path, {"r.sdoc": text, "a.py": "a = 1\n"})
    settings = ReviewSettings()
    asked = []

    class Provider:
        model = "claude-sonnet-5-6"

        def ask(self, _system: str, material: str, task: str, *_more: Any) -> Answer:
            asked.append((material, task))
            return Answer(NONE, Usage())

    done = [output.data(review(whole.snapshot(tmp_path, head, settings, [path]), Provider(), settings=settings,
                               run_analysers=lambda _shown: [])) for path in ("a.py", "r.sdoc")]
    assert [data["findings"] for data in done] == [[], []]
    assert all("The whole repository is reviewed as it is" in task for _, task in asked)
    result = whole.combine(done, whole.snapshot(tmp_path, head, settings), settings, Texts("English"))
    assert [found.rule for found in result.findings] == ["missing-target", "missing-target"]


def test_empty_tree_is_the_one_of_git(tmp_path: Path) -> None:
    """@relation(REV-052, scope=function)"""
    git(tmp_path, "init", "-q")
    head = commit(tmp_path, {"a": "1\n"})
    assert git(tmp_path, "mktree", "--missing") == Snapshot.whole(tmp_path, head).base


# Batches and a later start -----------------------------------------------------


def start_in_batches(world: Whole, more: str = "") -> None:
    world.order("standard")
    world.order(f"start {world.job().id} batch{more}")
    world.work()


def end_batches(world: Whole, *numbers: int) -> None:
    for number in numbers:
        world.batches.states[number] = "ended"
    world.now += 31
    world.work()


def test_parts_wait_for_their_batches_side_by_side(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-073, REV-127, scope=function)"""
    runs: list[Any] = []
    monkeypatch.setattr("clawdigger.analysers.run", lambda *_args, **_more: runs.append(1) or [])
    world.order("standard")
    full = world.job().estimate
    start_in_batches(world)
    assert world.job().estimate == pytest.approx(full / 2)
    assert (world.job().state, len(world.batches.sent)) == ("batch", 2)
    assert world.store.reserved() == pytest.approx(full / 2)
    world.push(1, {"d.py": "d = 1\n"})  # a pull request does not wait for them
    world.service.poll()
    world.now += 600
    world.answers = [NONE, NONE, NONE, ProviderError("no guide", Usage())]
    world.work()
    assert (1, "done") in world.states()
    world.batches.answers = [answer({"findings": [finding(path="b.py")]})]
    reserved = world.store.reserved()
    end_batches(world, 1)  # the second part overtakes the first one
    assert world.store.reserved() == pytest.approx(reserved - 0.1)  # what is spent counts only once
    assert len(world.batches.sent) == 3
    world.service = world.new_service()  # a restart loses nothing
    world.batches.answers = [answer(), *[answer(NONE | {"decisions": [decision(1, "keep")]}) for _ in range(6)]]
    end_batches(world, 0)
    number = 1
    while (number := number + 1) < len(world.batches.states):
        end_batches(world, number)
    assert world.batches.answers == []
    data = world.data()
    assert (world.job().state, data["parts"]) == ("done", {"done": 2, "total": 2})
    assert [found["path"] for found in data["findings"]] == ["b.py"]
    assert world.batches.direct == []
    assert world.store.reserved() == 0
    assert data["cost"] == pytest.approx(world.store.cost(world.job()))
    assert data["cost"] == pytest.approx(0.1 * len(world.batches.sent))
    assert len(runs) == 1 + 2 + 2  # the pull request, and each part once per start of the service


def test_only_some_parts_wait_at_the_same_time(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-127, scope=function)"""
    monkeypatch.setattr("clawdigger.service.BATCH_PARTS", 1)
    start_in_batches(world)
    assert len(world.batches.sent) == 1
    world.batches.answers = [answer(NONE)] * 3
    for number in range(3):
        end_batches(world, number)
    assert (world.store.parts(world.job())["done"], len(world.batches.sent)) == (1, 4)


def test_limits_hold_before_every_part_in_batches(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-073, REV-127, scope=function)"""
    monkeypatch.setattr(whole, "PART_LINES", 2)
    world = Whole(tmp_path, "limits: {five_hours: 0.4}\n")
    commit(world.origin, {"b.py": "b = 1\nbb = 2\n"})
    start_in_batches(world)  # a part costs about 0.26 $, so the second one does not fit
    assert (world.job().state, len(world.batches.sent)) == ("batch", 1)
    world.batches.answers = [answer(NONE)] * 3
    for number in range(3):
        end_batches(world, number)
    assert "are left (5 hours)" in world.job().reason
    world.now += 6 * 3600
    world.work()
    assert len(world.batches.sent) == 4


def test_part_that_fails_does_not_hold_up_the_others(world: Whole) -> None:
    """@relation(REV-073, REV-127, scope=function)"""
    start_in_batches(world)
    world.batches.answers = ["errored"] + [answer(NONE)] * 3
    end_batches(world, 0)
    for number in range(1, 4):
        end_batches(world, number)
    assert world.store.parts(world.job())["done"] == 1
    for _ in range(4):
        world.now += 30_000
        world.work()
        world.batches.answers = ["errored"]
        end_batches(world, len(world.batches.states) - 1)
    assert (world.job().state, world.data()["parts"]) == ("done", {"done": 1, "total": 2})
    assert world.data()["ended"].startswith("ProviderError: the batch failed")


def test_no_part_begins_after_one_has_failed_for_good(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-127, scope=function)"""
    monkeypatch.setattr("clawdigger.service.BATCH_PARTS", 1)
    start_in_batches(world)
    for number in range(5):
        assert (len(world.batches.sent), world.job().state) == (number + 1, "batch")
        world.batches.answers = ["errored"]
        end_batches(world, number)
        world.now += 30_000
        world.work()
    assert len(world.batches.sent) == 5
    assert world.store.parts(world.job())["open"] == 0
    assert world.job().state != "batch"


def test_stop_finishes_the_parts_that_have_begun_in_batches(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-073, scope=function)"""
    monkeypatch.setattr("clawdigger.service.BATCH_PARTS", 1)
    start_in_batches(world)
    world.order(f"stop {world.job().id}")
    world.batches.answers = [answer(NONE)] * 3
    for number in range(3):
        end_batches(world, number)
    assert (world.job().state, world.data()["parts"]) == ("done", {"done": 1, "total": 2})
    assert world.data()["ended"] == "stopped on the web page"


def test_batches_of_a_review_that_fails_are_taken_back(world: Whole) -> None:
    """@relation(REV-073, scope=function)"""
    start_in_batches(world)
    world.service._end_whole(world.job(), "failed", "broken")
    assert (world.job().state, len(world.store.cancelled())) == ("failed", 2)
    world.now += 31
    world.work()
    assert world.batches.states == ["canceling", "canceling"]


@pytest.mark.parametrize("batch", ["", " batch"])
def test_start_at_a_time(world: Whole, batch: str) -> None:
    """@relation(REV-074, scope=function)"""
    world.order("standard")
    at = world.now + 5000
    world.order(f"start {world.job().id}{batch} {at:.0f}")
    world.work()
    assert (world.job().state, world.job().ready_at, world.models, world.batches.sent) == ("waiting", at, [], [])
    world.now = at
    world.answers = [NONE] * 6
    world.work()
    assert world.job().state == ("batch" if batch else "done")


def test_stop_before_the_time_costs_nothing(world: Whole) -> None:
    """@relation(REV-074, scope=function)"""
    world.order("standard")
    world.order(f"start {world.job().id} batch {world.now + 5000:.0f}")
    world.order(f"stop {world.job().id}")
    world.work()
    assert (world.job().state, world.job().reason) == ("skipped", "stopped on the web page")
    assert world.batches.sent == []


def test_rest_goes_on_without_batches_to_be_finished_in_time(world: Whole) -> None:
    """@relation(REV-075, scope=function)"""
    start_in_batches(world, f" by={world.now + 7200:.0f}")
    world.now += 5900  # two parts of 10 minutes still fit
    world.work()
    assert (world.batches.direct, world.job().state) == ([], "batch")
    world.now += 750  # also the last one alone fits only just
    world.batches.answers = [answer(NONE)] * 6
    world.work()
    assert (world.job().state, world.data()["parts"]) == ("done", {"done": 2, "total": 2})
    assert (len(world.batches.sent), len(world.batches.direct)) == (2, 6)
    world.now += 31
    world.work()  # what was taken back is cancelled, and its cost will count
    assert world.batches.states == ["canceling", "canceling"]


def test_other_parts_stay_in_batches_if_one_was_enough(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-075, scope=function)"""
    start_in_batches(world, f" by={world.now + 7200:.0f}")
    world.now += 6100
    world.batches.answers = [answer(NONE)] * 3
    world.work()  # one part is left, and 1100 seconds are more than it needs
    assert (world.job().state, world.store.parts(world.job())["done"], len(world.batches.direct)) == ("batch", 1, 3)


def test_time_that_is_too_short_for_batches(world: Whole) -> None:
    """@relation(REV-075, scope=function)"""
    world.batches.answers = [answer(NONE)] * 6
    start_in_batches(world, f" by={world.now + 60:.0f}")
    assert (world.job().state, world.batches.sent, len(world.batches.direct)) == ("done", [], 6)


@pytest.mark.parametrize("finished", [0, 1])
def test_stop_at_once_takes_back_the_batches(world: Whole, finished: int) -> None:
    """@relation(REV-076, scope=function)"""
    start_in_batches(world)
    world.batches.answers = [answer(NONE)] * 3
    for number in (0, 2, 3)[:3 * finished]:
        end_batches(world, number)
    world.order(f"stop {world.job().id}")
    world.work()
    assert world.job().state == "batch"  # this one lets them finish
    world.order(f"abort {world.job().id}")
    world.now += 31
    world.work()
    assert world.job().state == ("done" if finished else "skipped")
    assert world.batches.states.count("canceling") == 2 - finished
    if finished:
        assert (world.data()["parts"], world.data()["ended"]) == ({"done": 1, "total": 2}, "stopped at once on the web page")
    assert world.store.reserved() == 0


@pytest.mark.parametrize("batch", ["", " batch"])
def test_stop_at_once_while_the_model_answers(world: Whole, monkeypatch: pytest.MonkeyPatch, batch: str) -> None:
    """@relation(REV-076, scope=function)"""
    world.order("standard")
    world.answers = [NONE] * 6
    world.batches.answers = [answer(NONE)] * 6
    spend = world.store.spend

    def stop(job: Any, *more: Any) -> None:
        spend(job, *more)
        world.order(f"abort {job.id}")

    monkeypatch.setattr(world.store, "spend", stop)
    world.order(f"start {world.job().id}{batch}" + (f" by={world.now:.0f}" if batch else ""))  # both without batches
    world.work()
    assert (world.job().state, world.job().reason) == ("skipped", "stopped at once on the web page")
    assert len(world.store.spent()) == 1  # the answer that was on its way is paid, and there is no other one


def test_batch_that_is_sent_during_the_stop_is_taken_back(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-076, scope=function)"""
    create = world.batches.create

    def stopped(requests: Any) -> Any:
        world.order(f"abort {world.job().id}")
        return create(requests)

    monkeypatch.setattr(world.batches, "create", stopped)
    start_in_batches(world)
    world.now += 31
    world.work()
    assert (world.job().state, world.batches.states) == ("skipped", ["canceling"])


@pytest.mark.parametrize("batch", ["", " batch"])
def test_stop_at_once_before_the_first_request(world: Whole, monkeypatch: pytest.MonkeyPatch, batch: str) -> None:
    """@relation(REV-076, scope=function)"""
    monkeypatch.setattr("clawdigger.analysers.run", lambda *_, **_more: world.order(f"abort {world.job().id}") or [])
    world.order("standard")
    world.order(f"start {world.job().id}{batch}")
    world.work()
    assert (world.job().state, world.store.spent(), world.batches.sent) == ("skipped", [], [])


def test_stop_at_once_while_the_tools_run(world: Whole, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-076, scope=function)"""
    monkeypatch.setattr("clawdigger.provider._result", lambda *_: world.order(f"abort {world.job().id}") or {})
    world.batches.answers = [answer()]
    start_in_batches(world, f" by={world.now:.0f}")
    assert (world.job().state, len(world.batches.direct)) == ("skipped", 1)


def test_parts_stay_in_batches_if_the_full_price_does_not_fit(tmp_path: Path) -> None:
    """@relation(REV-075, scope=function)"""
    world = Whole(tmp_path, "limits: {five_hours: 0.45}\n")  # a part costs about 0.26 $ in batches, or 0.53 $
    start_in_batches(world, f" by={world.now + 7200:.0f}")
    world.now += 7000
    world.work()
    assert (world.job().state, world.batches.states, world.batches.direct) == ("batch", ["in_progress"], [])


def test_a_pause_does_not_keep_begun_parts_in_batches(world: Whole) -> None:
    """@relation(REV-075, scope=function)"""
    start_in_batches(world, f" by={world.now + 7200:.0f}")
    for _ in range(2):  # both parts begin
        world.work()
    assert len(world.batches.sent) == 2
    world.control.pause("a/b")
    world.now += 7000
    world.batches.answers = [answer(NONE)] * 6
    world.work()
    assert (world.job().state, len(world.batches.direct)) == ("done", 6)
