"""The entry of a review among the checks of a commit."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest
from test_publish import GUIDE, Board, Server, found, key, later  # noqa: F401
from test_review import decision, finding
from test_service import NONE, World

from clawdigger import publish
from clawdigger.control import Control
from clawdigger.github import GitHub
from clawdigger.platform import Check, PlatformError
from clawdigger.provider import ProviderError, Usage
from clawdigger.review import Progress
from clawdigger.store import can_start_now
from clawdigger.texts import Texts


class Checks(Board):
    """Also has checks."""

    def __init__(self, world: World) -> None:
        super().__init__(world)
        self.runs: list[tuple[str, int, Check]] = []  # commit, job and the newest state
        self.calls = 0
        self.refuse: list[PlatformError] = []
        github: Any = world.github
        github.show_check = self.show_check

    def show_check(self, _repository: str, head: str, job: int, run: int | None, address: str, check: Check) -> int:
        self.calls += 1
        if self.refuse:
            raise self.refuse.pop(0)
        self.address = address
        if run is None:
            self.runs.append((head, job, check))
            return len(self.runs)
        self.runs[run - 1] = (head, job, check)
        return run

    def states(self) -> list[tuple[int, str, str, str]]:
        return [(job, check.status, check.conclusion, check.title) for _head, job, check in self.runs]


@pytest.fixture
def world(tmp_path: Path) -> World:
    return World(tmp_path, "publish: [a/b]\n")


@pytest.fixture
def checks(world: World) -> Checks:
    return Checks(world)


def test_from_the_queue_to_the_result(world: World, checks: Checks) -> None:
    """@relation(REV-044, scope=function)"""
    head = world.push(1, {"b.py": "a = 1\nb = 2\n"})
    world.service.poll()
    assert checks.runs == [(head, 1, Check("queued", "", "The review starts in about 5 min",
                                             "It starts by itself. `@digger review` starts it at once."))]
    job = world.store.next_job(world.now + 3600)
    assert job is not None
    world.service.poll()
    assert checks.states() == [(1, "in_progress", "", "The review is running")]
    world.store.postpone(job, world.now, "")
    world.answers = [{"findings": [finding()]}, NONE, NONE, {"decisions": [decision(1, "keep")]}, GUIDE]
    world.round()
    calls = checks.calls
    world.service.poll()
    assert checks.states() == [(1, "completed", "neutral", "Changes recommended")]
    assert checks.runs[0][2].summary.startswith("Open findings: 1. This is only a hint, not an approval.\n\n**Candidates: 1, dropped: 0**")
    world.service.poll()
    assert checks.calls == calls + 1  # nothing new, nothing written


def test_new_push_replaces_a_waiting_review(world: World, checks: Checks) -> None:
    """@relation(REV-044, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    head = world.push(1, {"b.py": "a = 2\n"})
    world.service.poll()
    assert checks.states() == [(1, "completed", "skipped", "Replaced by a newer review"),
                               (2, "queued", "", "The review starts in about 5 min")]
    assert checks.runs[1][0] == head


def test_merge_conflict_is_named(world: World, checks: Checks) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=True)
    world.round()
    for _ in range(2):  # the same while it is about to look again
        world.service.poll()
        assert checks.runs[0][2] == Check("queued", "", "The review waits until the merge conflict is resolved",
                                          "Then it starts by itself. `@digger review` starts it at once.")
        world.now += 600


def test_no_entry_for_what_is_not_reviewed(world: World, checks: Checks) -> None:
    """@relation(REV-044, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, author=9)
    world.round()
    assert world.states() == [(1, "skipped")]
    assert checks.runs == []
    world.push(2, {"b.lock": "a\n"})  # this turns out only when the review starts
    world.round()
    world.service.poll()
    assert checks.states() == [(2, "completed", "skipped", "No review")]


def test_works_without_the_permission(world: World, checks: Checks, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-044, scope=function)"""
    checks.refuse = [PlatformError("no permission", 403)]
    found(world)
    world.service.poll()
    world.service.poll()
    assert world.states() == [(1, "done")]
    assert len(checks.guides) == 1
    assert (checks.calls, caplog.text.count("not shown among the checks")) == (1, 1)  # not in every look
    world.now += 3600
    world.push(1, {"b.py": "a = 3\n"})
    world.service.poll()
    assert checks.states() == [(2, "queued", "", "The review starts in about 5 min")]  # the first one ended without an entry


def test_refused_commit_and_failure_of_the_platform(world: World, checks: Checks) -> None:
    """@relation(REV-044, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    checks.refuse = [PlatformError("down", 502), PlatformError("No commit found", 422)]
    for _ in range(3):
        world.service.poll()
    assert (checks.calls, checks.runs) == (2, [])  # tried again after 502, but not after 422


@pytest.mark.parametrize(("row", "expected"), [
    ({"state": "waiting", "reason": "PlatformError: secret", "attempts": 1},
     ("queued", "", "An attempt failed. The next one starts by itself.")),
    ({"state": "waiting", "reason": "0.10 $ are left"}, ("queued", "", "0.10 $ are left")),
    ({"state": "batch"}, ("in_progress", "", "The result comes into the pull request.")),
    ({"state": "refused", "reason": "@all too expensive"}, ("completed", "neutral", "@\u200ball too expensive")),
    ({"state": "failed", "reason": "secret"}, ("completed", "neutral", "The log of the service has the reason.")),
    ({"post": "waiting"}, ("in_progress", "", "The result comes into the pull request.")),
    ({"post": "failed"}, ("completed", "neutral", "The log of the service has the reason.")),
    ({"post": "superseded"}, ("completed", "skipped", "Replaced by a newer review")),
    ({"post": "waiting", "verdict": "Only small remarks", "pending": 2},
     ("completed", "success", "Open findings: 2. This is only a hint, not an approval.")),
])
def test_states(row: dict[str, Any], expected: tuple[str, str, str]) -> None:
    """@relation(REV-044, scope=function)"""
    empty = {"state": "done", "reason": "", "attempts": 0, "progress": None, "ready_at": 0, "post": None, "verdict": "",
             "pending": 0}
    check = publish.check(empty | row, Texts("English"), 60, "")
    assert check is not None
    assert (check.status, check.conclusion, check.summary) == expected
    assert publish.check(empty | {"post": "done"}, Texts("English"), 60, "") is None
    for post in (None, "off"):  # the repository was deactivated while the review ran
        ended = publish.check(empty | {"post": post}, Texts("English"), 60, "")
        assert ended is not None
        assert (ended.status, ended.summary) == ("completed", "ClawDigger does not write here any more.")


@pytest.mark.parametrize(("row", "title"), [
    ({"ready_at": 1300}, "The review starts in about 5 min"),
    ({"ready_at": 1001}, "The review starts in about 1 min"),
    ({"ready_at": 1000 + 3600}, "The review starts in about 60 min"),
    ({"ready_at": 1000 + 11 * 60}, "The review starts in about 15 min"),
    ({"ready_at": 1000 + 5 * 3600, "reason": "0.10 $ are left"}, "Next attempt in about 5 h"),
    ({"ready_at": 1120, "attempts": 1}, "Next attempt in about 2 min"),
    ({"ready_at": 580}, "The review has been waiting for 7 min"),
])
def test_time_of_waiting(row: dict[str, Any], title: str) -> None:
    """@relation(REV-044, scope=function)"""
    waiting = {"state": "waiting", "reason": "", "attempts": 0, "progress": None, "post": None, "verdict": "", "pending": 0}
    check = publish.check(waiting | row, Texts("English"), 1000, "")
    assert check is not None
    assert check.title == title


def test_time_of_waiting_is_brought_up_to_date(world: World, checks: Checks) -> None:
    """@relation(REV-055, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    for seconds, title, calls in ((0, "The review starts in about 5 min", 1), (1, "The review starts in about 5 min", 1),
                                  (180, "The review starts in about 2 min", 2),
                                  (180, "The review has been waiting for 2 min", 3)):
        world.now += seconds
        world.service.poll()
        assert (checks.states()[0][3], checks.calls) == (title, calls)


def test_waiting_check_links_to_the_button(tmp_path: Path) -> None:
    """@relation(REV-072, scope=function)"""
    world = World(tmp_path, "publish: [a/b]\nweb: {address: 'https://digger.lan'}\n")
    checks = Checks(world)
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    assert checks.address == "https://digger.lan/jobs/1"
    assert world.store.next_job(world.now + 3600)
    world.service.poll()
    assert checks.address == "https://github.com/a/b/pull/1"


def test_start_from_the_web_page(world: World, checks: Checks) -> None:
    """@relation(REV-072, scope=function)"""
    control = Control(world.settings.control)
    world.settings.control.mkdir()
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    control.start(1, "mole")
    control.start(99, "")
    control.pause("a/b")
    world.service.starts()
    assert (world.states(), control.starts()) == ([(1, "waiting")], {})  # paused, and there is no job 99
    control.end_pause("a/b")
    control.start(1, "")
    world.service.starts()
    assert (world.states(), control.starts()) == ([(1, "superseded"), (1, "waiting")], {})
    world.answers = [NONE, NONE, NONE, GUIDE]
    while world.service.work():  # without any time in between
        pass
    assert world.states() == [(1, "superseded"), (1, "done")]
    assert {(run.command, run.author) for run in world.store.runs("a/b")} == {("review", "web page")}
    control.start(2, "mole")  # from a page that is out of date
    world.service.starts()
    assert len(world.states()) == 2


def test_start_keeps_what_was_paid(world: World, checks: Checks) -> None:
    """@relation(REV-072, scope=function)"""
    control = Control(world.settings.control)
    world.settings.control.mkdir()
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [NONE, ProviderError("down", Usage())]
    world.round()
    world.service.poll()
    assert checks.runs[0][2].summary.endswith("The next one starts by itself. `@digger review` starts it at once.")
    control.start(1, "mole")
    world.service.starts()
    world.answers = [NONE, NONE, GUIDE]  # the first step is not asked again
    while world.service.work():
        pass
    assert (world.states(), world.answers) == ([(1, "done")], [])
    assert {(run.command, run.author) for run in world.store.runs("a/b")} == {("", ""), ("review", "mole")}


def test_limit_after_a_failed_attempt(world: World, checks: Checks) -> None:
    """@relation(REV-072, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [ProviderError("down", Usage())]
    world.round()
    job = world.store.latest_job("a/b", 1)
    assert job is not None and job.attempts == 1
    world.store.spend(job, "claude-sonnet-5-6", Usage(input=2_900_000), world.now)
    world.round()
    job = world.store.latest_job("a/b", 1)
    assert job is not None and (job.state, job.attempts) == ("waiting", 1)
    assert job.reason.startswith("limit: ")
    assert not can_start_now(vars(job), world.now)
    world.service.poll()
    summary = checks.runs[0][2].summary
    assert "at once" not in summary and "are left" in summary and "limit: " not in summary


@pytest.mark.parametrize(("change", "expected"), [
    ({}, True), ({"requested": 1}, False), ({"number": 0}, False), ({"ready_at": 5}, False),
    ({"reason": "a limit"}, False), ({"reason": "down", "attempts": 1}, True), ({"reason": "limit: x", "attempts": 1}, False), ({"state": "running"}, False),
    ({"state": "batch", "batch_since": 1.0, "ready_at": 5}, True), ({"state": "running", "batch_since": 1.0}, True),
    ({"state": "done", "batch_since": 1.0}, False)])
def test_what_can_be_started(change: dict[str, Any], expected: bool) -> None:
    """@relation(REV-072, scope=function)"""
    job = {"number": 1, "requested": 0, "state": "waiting", "reason": "", "attempts": 0, "ready_at": 20, "batch_since": None}
    assert can_start_now(job | change, 10) is expected


def test_requested_review_has_no_link_to_a_button(tmp_path: Path) -> None:
    """@relation(REV-072, scope=function)"""
    world = World(tmp_path, "publish: [a/b]\nweb: {address: 'https://digger.lan'}\n")
    checks = Checks(world)
    world.push(1, {"b.py": "a = 1\n"})
    world.service.request("a/b", 1, force=False)
    world.service.poll()
    assert checks.address == "https://github.com/a/b/pull/1"
    assert "at once" not in checks.runs[0][2].summary


def test_start_from_the_web_page_that_fails(world: World, checks: Checks) -> None:
    """@relation(REV-072, scope=function)"""
    control = Control(world.settings.control)
    world.settings.control.mkdir()
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    github: Any = world.github

    def fail(*_given: Any) -> None:
        raise PlatformError("down", 502)

    github.pull = fail
    control.start(1, "mole")
    world.service.starts()
    assert (world.states(), control.starts(), world.store.runs("a/b")) == ([(1, "waiting")], {}, [])


def test_start_from_the_web_page_is_shown_at_once(
    world: World, checks: Checks, caplog: pytest.LogCaptureFixture
) -> None:
    """@relation(REV-044, REV-072, scope=function)"""
    control = Control(world.settings.control)
    world.settings.control.mkdir()
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    control.start(1, "mole")
    world.service.starts()
    assert [state[0] for state in checks.states()] == [1, 2]
    world.answers = [NONE, NONE, NONE, GUIDE]
    while world.service.work():  # over before the next look
        pass
    world.service.poll()
    assert [state[:3] for state in checks.states()] == [(1, "completed", "skipped"), (2, "completed", "success")]
    world.push(2, {"c.py": "a = 1\n"})
    world.service.poll()
    checks.refuse = [PlatformError("down", 502)]
    control.start(3, "mole")
    assert not world.store.is_done(-3)
    world.service.starts()
    assert "not shown among the checks yet" in caplog.text
    assert world.store.is_done(-3)


def test_github(key: str) -> None:  # noqa: F811
    """@relation(REV-019, REV-044, scope=function)"""
    server = Server()
    github = GitHub("https://github.com", 7, key, server)
    assert github.show_check("a/b", "abc", 3, None, "https://x", Check("queued", "", "T", "S")) == 5
    assert github.show_check("a/b", "abc", 3, 5, "https://x", Check("completed", "success", "T", "S")) == 5
    common = {"name": "ClawDigger", "external_id": "3", "details_url": "https://x",
              "output": {"title": "T", "summary": "S"}}
    assert [call for call in server.calls if call[2] == "Bearer checks"] == [
        ("POST", "/repos/a/b/check-runs", "Bearer checks", common | {"status": "queued", "head_sha": "abc"}),
        ("PATCH", "/repos/a/b/check-runs/5", "Bearer checks", common | {"conclusion": "success"})]
    with pytest.raises(PlatformError, match="Checks: Read and write") as error:
        GitHub("https://github.com", 7, key, Server(may_check=False)).show_check(
            "a/b", "abc", 3, None, "https://x", Check("queued", "", "T", "S"))
    assert error.value.status == 403


def test_progress_of_a_running_review(world: World, checks: Checks, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-056, scope=function)"""
    seen: list[Check] = []
    keep = world.store.keep_progress

    def look(*given: Any) -> None:
        keep(*given)
        world.service.poll()
        seen.append(checks.runs[-1][2])

    monkeypatch.setattr(world.store, "keep_progress", look)
    world.push(1, {"b.py": "a = 1\nb = 2\n"})
    world.answers = [{"findings": [finding(title="Real @all"), finding(title="Wrong")]}, NONE, NONE,
                     {"decisions": [decision(1, "keep"), decision(2, "drop")]}, GUIDE]
    world.round()
    assert [check.title for check in seen] == [
        "Step 1 of 6: Static analysers", "Step 2 of 6: Search line by line",
        "Step 3 of 6: Search for errors in sequences", "Step 4 of 6: Clean code", "Step 5 of 6: Counter-check",
        "Step 6 of 6: Write the guide and the result"]
    assert "Candidates" not in seen[1].summary
    assert seen[4].summary == (
        "- ✅ Static analysers\n- ✅ Search line by line\n- ✅ Search for errors in sequences\n- ✅ Clean code\n"
        "- ▶️ **Counter-check**\n- ▫️ Write the guide and the result\n\n"
        "**Candidates so far, before the counter-check: 2**\n\n- Real @\u200ball\n- Wrong\n\n"
        "The result comes into the pull request.")
    world.service.poll()
    assert checks.runs[0][2].summary == (
        "Open findings: 1. This is only a hint, not an approval.\n\n"
        "**Candidates: 2, dropped: 1**\n\n- Real @\u200ball\n- ~~Wrong~~ · dropped")
    seen.clear()
    later(world, 1, "open")
    assert [check.title for check in seen] == [
        "Step 1 of 4: Static analysers", "Step 2 of 4: Search for errors", "Step 3 of 4: Counter-check",
        "Step 4 of 4: Write the guide and the result"]
    assert "Candidates" not in seen[-1].summary  # the finding that stands is none


def test_progress_while_the_result_is_written() -> None:
    """@relation(REV-056, scope=function)"""
    row = {"state": "done", "reason": "", "attempts": 0, "ready_at": 0, "post": "waiting", "verdict": "", "pending": 0,
           "progress": '{"steps": ["Counter-check", "Write the guide and the result"], "done": 1, "found": [], "dropped": ["A"], "decided": true}'}
    check = publish.check(row, Texts("German"), 60, "")
    assert check is not None
    assert check.title == "Schritt 2 von 2: Guide und Ergebnis schreiben"
    assert "**Kandidaten: 1, verworfen: 1**\n\n- ~~A~~ · verworfen" in check.summary


def test_progress_does_not_go_back(world: World, checks: Checks) -> None:
    """@relation(REV-056, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    job = world.store.latest_job("a/b", 1)
    assert job is not None

    def kept(*given: Any) -> Any:
        world.store.keep_progress(job, Progress(*given))
        return json.loads(world.store.checks("a/b")[0]["progress"])

    assert kept(["A", "B", "C"], 1, ["x"], ["y"])["done"] == 1
    assert kept(["A", "B", "C"], 0, [], [])["found"] == ["x"]  # goes on after a pause
    assert kept(["A", "C"], 0, [], [])["done"] == 0  # another review
    kept(["A", "C"], 1, [], [])
    world.store.begin(job, "another model", 0.1, None)
    assert kept(["A", "C"], 0, [], [])["done"] == 0  # from the start


def test_count_of_candidates_with_an_unusable_one() -> None:
    """@relation(REV-056, scope=function)"""
    row = {"progress": json.dumps(vars(Progress(["A", "B"], 1, ["x", "y"], ["z"])))}
    assert publish._candidates(row, Texts("English")).splitlines() == [
        "**Candidates so far, before the counter-check: 3**", "", "- x", "- y", "- ~~z~~ · dropped"]
