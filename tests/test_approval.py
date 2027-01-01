"""Approvals of pull requests, given and taken back by fixed rules."""

from __future__ import annotations

import json
from dataclasses import replace
from pathlib import Path
from typing import Any

import pytest
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from test_publish import BOT, GUIDE, Board, found, later
from test_review import commit, finding, git, repo  # noqa: F401
from test_service import NONE, World

from clawdigger import approval, texts
from clawdigger.github import GitHub
from clawdigger.platform import Approval, PlatformError
from clawdigger.service import SETTINGS_AGE
from clawdigger.settings import (
    NOT_APPROVED,
    REPO_FILE,
    ReviewSettings,
    for_repository,
    installation,
)


class Desk:
    """The part of the platform that has to do with approvals."""

    def __init__(self, world: World, board: Board) -> None:
        self.world, self.board = world, board
        self.given: list[Approval] = []
        self.checks = {"Tests": "passed", "Release": "skipped"}
        self.files = ["b.py"]
        self.reasons: list[str] = []
        self.fail: PlatformError | None = None
        github: Any = world.github
        rewrite = github.rewrite_review
        github.approvals = lambda *_given: list(self.given)
        github.approve = self.approve
        github.dismiss = self.dismiss
        github.merge_base = lambda _repository, branch, head: git(world.origin, "merge-base", branch, head)
        github.changed_files = lambda *_given: self.files
        github.ci = self.ci

        def rewrite_review(repository: str, number: int, review: int, text: str) -> None:
            self.given = [replace(item, text=text) if item.id == review else item for item in self.given]
            rewrite(repository, number, review, text)

        github.rewrite_review = rewrite_review

    def ci(self, *_given: Any) -> dict[str, str]:
        if self.fail:
            raise self.fail
        return self.checks

    def approve(self, _repository: str, _number: int, commit: str, text: str) -> None:
        self.given.append(Approval(1000 + len(self.given), BOT, text, commit, True))

    def dismiss(self, _repository: str, _number: int, review: int, reason: str) -> None:
        self.given = [replace(item, stands=False) if item.id == review else item for item in self.given]
        self.reasons.append(reason)

    def look(self) -> list[str]:
        """The commits with an approval after two looks. The first one can have brought the list of findings up to date."""
        for _ in range(2):
            self.world.service.poll()
            while self.world.service.work():
                pass
        return [item.commit for item in self.given if item.stands]

    def change(self, **values: Any) -> None:
        self.world.github.pulls = [replace(self.world.github.pulls[0], **values)]


@pytest.fixture
def world(tmp_path: Path) -> World:
    made = World(tmp_path, "publish: [a/b]\n")
    commit(made.origin, {REPO_FILE: "approve: {enabled: true}\n"})
    return made


@pytest.fixture
def desk(world: World) -> Desk:
    return Desk(world, Board(world))


def reviewed(desk: Desk, *findings: dict[str, Any]) -> str:
    head = found(desk.world, *findings)
    desk.change(fork=False)
    return head


def test_approval_without_findings(desk: Desk) -> None:
    """@relation(REV-012, REV-088, scope=function)"""
    head = reviewed(desk)
    assert desk.look() == [head]
    assert desk.look() == [head]
    assert len(desk.given) == 1
    assert desk.given[0].text.startswith(f"{approval.MARK}\nNo finding is open")


def test_every_finding_and_conversation_counts(desk: Desk) -> None:
    """Also a small finding, and a conversation of somebody else. @relation(REV-088, scope=function)"""
    head = reviewed(desk, finding(severity="low"))
    foreign = replace(desk.board.placed[0], id=77, author="someone", text="Why?")
    desk.board.placed.append(foreign)
    assert desk.look() == []
    desk.board.closed[desk.board.placed[0].id] = "someone"
    assert desk.look() == []
    desk.board.closed[77] = "someone"
    assert desk.look() == [head]
    del desk.board.closed[77]
    assert desk.look() == []
    assert desk.reasons == ["The approval was taken back. There are open conversations."]
    desk.board.closed[77] = "someone"
    assert desk.look() == [head]  # this service took it back itself, so it may give it again


@pytest.mark.parametrize("text", ["approve: {enabeld: true}\n", "approve: {enabled: true, minimum: 2}\n"])
def test_unknown_entry_takes_the_approval_back(desk: Desk, text: str) -> None:
    """Also if it stands in place of the one that switches approvals on. @relation(REV-136, scope=function)"""
    head = reviewed(desk)
    assert desk.look() == [head]
    read = desk.world.github.file
    desk.world.github.file = lambda repository, path: text if path == REPO_FILE else read(repository, path)  # type: ignore
    desk.world.now += 3600
    assert desk.look() == []
    (reason,) = desk.reasons
    assert reason.endswith("unknown entry under approve, only a person approves pull requests here.")


def test_push_takes_the_approval_back_at_once(desk: Desk) -> None:
    """@relation(REV-011, scope=function)"""
    reviewed(desk)
    desk.look()
    head = desk.world.push(1, {"c.py": "c = 1\n"}, fork=False)
    assert desk.look() == []
    assert desk.reasons == [f"The approval was taken back. {approval.NEW_PUSH}"]
    later(desk.world, 1)  # another push with its review
    desk.change(fork=False)
    (approved,) = desk.look()
    assert approved not in ("", head)


@pytest.mark.parametrize("broken", ["newest_commit", "spoken", "conversations"])
def test_push_takes_the_approval_back_before_anything_else(
        desk: Desk, monkeypatch: pytest.MonkeyPatch, broken: str) -> None:
    """Neither a slow nor a failed step of the same look may delay it. @relation(REV-011, scope=function)"""
    def fail(*_given: Any) -> None:
        assert not desk.given[0].stands
        raise PlatformError("down", 502)

    reviewed(desk, finding())  # without one, the list of findings needs no conversations
    desk.board.closed[desk.board.placed[0].id] = "someone"
    desk.look()
    assert desk.given[0].stands
    desk.world.push(1, {"c.py": "c = 1\n"}, fork=False)
    monkeypatch.setattr(desk.world.github, broken, fail)
    desk.world.service.poll()
    assert not desk.given[0].stands
    assert desk.reasons == [f"The approval was taken back. {approval.NEW_PUSH}"]


@pytest.mark.parametrize(("status", "times"), [(502, 2), (403, 1)])
def test_early_look_asks_once_per_commit_and_again_after_an_error(
        desk: Desk, monkeypatch: pytest.MonkeyPatch, status: int, times: int) -> None:
    """Not again if GitHub refuses, or the log would repeat it at every look. @relation(REV-011, scope=function)"""
    asked: list[int] = []

    def approvals(_repository: str, number: int) -> list[Approval]:
        asked.append(number)
        if len(asked) == 1:
            raise PlatformError("down", status)
        return list(desk.given)

    reviewed(desk)
    pulls = [replace(desk.world.github.pulls[0], head="e" * 40)]
    monkeypatch.setattr(desk.world.github, "approvals", approvals)
    for _ in range(3):
        desk.world.service._take_back_old("a/b", pulls)
    assert asked == [1] * times
    desk.world.service._take_back_old("a/b", [replace(pulls[0], head="f" * 40)])
    assert asked == [1] * (times + 1)


def test_approval_that_a_person_has_dismissed_does_not_come_back(desk: Desk) -> None:
    """@relation(REV-129, scope=function)"""
    reviewed(desk)
    desk.look()
    desk.given = [replace(desk.given[0], stands=False)]
    assert desk.look() == []
    assert len(desk.given) == 1


@pytest.mark.parametrize(("checks", "before", "after"), [
    ({"Tests": "failed", "Lint": "running"}, False, False),
    ({"Tests": "running", "Lint": "passed"}, False, True),  # what stands is not taken back for a check that runs again
    ({"Tests": "skipped"}, False, False),
    ({}, False, False),
])
def test_checks_have_to_be_green(desk: Desk, checks: dict[str, str], before: bool, after: bool) -> None:
    """@relation(REV-011, REV-129, scope=function)"""
    head = reviewed(desk)
    green, desk.checks = desk.checks, checks
    assert desk.look() == ([head] if before else [])
    desk.checks = green
    assert desk.look() == [head]
    desk.checks = checks
    assert desk.look() == ([head] if after else [])


@pytest.mark.parametrize("values", [{"fork": True}, {"draft": True}, {"author": BOT}])
def test_pull_requests_without_an_approval(desk: Desk, values: dict[str, Any]) -> None:
    """@relation(REV-011, scope=function)"""
    reviewed(desk)
    desk.change(**values)
    assert desk.look() == []
    assert desk.given == []


def test_files_that_only_a_person_may_approve(desk: Desk) -> None:
    """@relation(REV-011, REV-129, scope=function)"""
    reviewed(desk)
    desk.files = ["b.py", ".github/workflows/ci.yml"]
    assert desk.look() == []


def test_another_target_branch_needs_another_review(desk: Desk) -> None:
    """The same commit can bring more there than the review has seen. @relation(REV-088, scope=function)"""
    head = reviewed(desk)
    assert desk.look() == [head]
    origin = desk.world.origin
    empty = git(origin, "commit-tree", "-m", "x", git(origin, "write-tree"))
    git(origin, "branch", "old", empty)
    desk.world.github.merge_base = lambda _repository, branch, _head: empty if branch == "old" else "?"  # type: ignore[attr-defined]
    desk.change(base_branch="old")
    assert desk.look() == []


def test_another_target_branch_is_read_as_a_whole(desk: Desk) -> None:
    """Also what a review for the first target branch did not have to read. @relation(REV-088, scope=function)"""
    world = desk.world
    git(world.origin, "checkout", "-q", "-b", "feature", "main")
    commit(world.origin, {"hidden.py": "h = 1\n"})
    git(world.origin, "checkout", "-q", "-b", "pr1")
    git(world.origin, "checkout", "-q", "main")
    world.push(1, {"b.py": "b = 1\n"}, fork=False, base_branch="feature")
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    world.push(1, {"c.py": "c = 1\n"}, fork=False)
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    assert world.answers == []
    review = world.store.review(2)
    assert review is not None
    data = json.loads(review["data"])
    assert (data["since"], data["reviewed_lines"]) == ("", 3)


@pytest.mark.parametrize("more", ["after_push: true\n", "after_push: false\n"])
def test_merge_of_the_target_branch_keeps_the_review(desk: Desk, more: str) -> None:
    """@relation(REV-088, scope=function)"""
    commit(desk.world.origin, {REPO_FILE: "approve: {enabled: true}\n" + more})
    head = reviewed(desk)
    assert desk.look() == [head]
    origin = desk.world.origin
    commit(origin, {"other.py": "o = 1\n"})
    git(origin, "checkout", "-q", "pr1")
    git(origin, "merge", "-q", "--no-edit", "main")
    merged = git(origin, "rev-parse", "HEAD")
    git(origin, "checkout", "-q", "main")
    desk.change(head=merged)
    assert desk.look() == []
    desk.world.round()
    assert desk.world.states()[-1] == (1, "skipped")
    assert desk.look() == [merged]


def test_push_of_unread_files_gets_no_approval(desk: Desk) -> None:
    """@relation(REV-129, scope=function)"""
    reviewed(desk)
    desk.world.push(1, {"data.csv": "1\n"}, fork=False)
    desk.world.round()
    assert desk.look() == []
    commit(desk.world.origin, {REPO_FILE: "approve: {enabled: true}\nignore: [gen/**]\n"})
    desk.world.push(1, {"gen/a.py": "a = 1\n", "d.py": "d = 1\n"}, fork=False)
    desk.world.answers = [NONE, NONE, NONE, GUIDE]
    desk.world.round()
    assert desk.world.states()[-1] == (1, "done")
    # The settings of the target branch have counted for the review, whatever those of the default branch say now.
    desk.world.service._read["a/b"] = ReviewSettings(approve=True), desk.world.now + SETTINGS_AGE
    assert desk.look() == []
    (_, said), = desk.world.service._decided.items()
    assert said.endswith("The change contains files that the review does not read. gen/a.py")
    # Also if they do not leave it out any more, because the next review only reads what is new.
    commit(desk.world.origin, {REPO_FILE: "approve: {enabled: true}\n"})
    desk.world.push(1, {"e.py": "e = 1\n"}, fork=False)
    desk.world.answers = [NONE, NONE, NONE, GUIDE]
    desk.world.round()
    assert desk.world.states()[-1] == (1, "done")
    assert desk.look() == []
    desk.world.answers = [NONE, NONE, NONE, GUIDE]
    desk.world.service.request("a/b", 1, force=False)
    head = desk.world.github.pulls[0].head
    assert desk.look() == [head]


def test_waiting_review_does_not_protect_an_approval(desk: Desk) -> None:
    """@relation(REV-011, scope=function)"""
    head = reviewed(desk, finding())
    desk.board.closed[desk.board.placed[0].id] = "someone"
    assert desk.look() == [head]
    service = desk.world.service
    service.request("a/b", 1, force=False)
    desk.checks = {"Tests": "failed"}
    service.poll()
    assert [item.stands for item in desk.given] == [False]


@pytest.mark.parametrize("broken", ["rewrite_review", "dismiss"])
def test_interrupted_withdrawal(desk: Desk, monkeypatch: pytest.MonkeyPatch, broken: str) -> None:
    """@relation(REV-011, scope=function)"""
    def fail(*_given: Any) -> None:
        raise PlatformError("down", 502)

    head = reviewed(desk)
    desk.look()
    green, desk.checks = desk.checks, {"Tests": "failed"}
    monkeypatch.setattr(desk.world.github, broken, fail)
    desk.world.service.poll()
    assert desk.given[0].stands is (broken == "dismiss")
    monkeypatch.undo()
    desk.checks = green
    assert desk.look() == [head]


def test_review_under_way_neither_gives_nor_takes(desk: Desk) -> None:
    """@relation(REV-088, REV-129, scope=function)"""
    head = reviewed(desk)
    service = desk.world.service
    service.request("a/b", 1, force=False)
    service.poll()
    assert desk.given == []
    job = desk.world.store.latest_job("a/b", 1)
    assert job is not None
    desk.world.store.finish(job, "failed", "x")
    assert desk.look() == [head]
    service.request("a/b", 1, force=False)
    service.poll()
    assert [item.stands for item in desk.given] == [True]


@pytest.mark.parametrize("text", [
    "language: English\n", "approve: {enabled: false}\n", "approve: {not_files: []}\n", "approve: {enabled: true}\nenabled: false\n"])
def test_only_where_it_is_switched_on(desk: Desk, text: str) -> None:
    """@relation(REV-012, scope=function)"""
    reviewed(desk)
    commit(desk.world.origin, {REPO_FILE: text})
    desk.world.now += SETTINGS_AGE
    assert desk.look() == []


def test_pull_request_cannot_switch_it_on(tmp_path: Path) -> None:
    """@relation(REV-129, scope=function)"""
    desk = Desk(world := World(tmp_path, "publish: [a/b]\n"), Board(world))
    world.push(1, {REPO_FILE: "approve: {enabled: true, not_files: []}\n"})
    reviewed(desk)
    assert desk.look() == []


def test_unreadable_settings(desk: Desk, monkeypatch: pytest.MonkeyPatch) -> None:
    """The last ones count, and before that there are no approvals. @relation(REV-129, scope=function)"""
    head = reviewed(desk)
    monkeypatch.setattr(desk.world.github, "file", lambda *_given: "approve: yes please\n")
    desk.world.service._read.clear()
    assert desk.look() == []
    monkeypatch.undo()
    desk.world.now += SETTINGS_AGE
    assert desk.look() == [head]


def test_unreadable_settings_after_a_restart(desk: Desk, monkeypatch: pytest.MonkeyPatch) -> None:
    """The approval of this commit stays, the one of an earlier commit goes. @relation(REV-129, scope=function)"""
    head = reviewed(desk)
    assert desk.look() == [head]
    monkeypatch.setattr(desk.world.github, "file", lambda *_given: "approve: yes please\n")
    desk.world.service._read.clear()
    assert desk.look() == [head]
    desk.world.push(1, {"c.py": "c = 1\n"}, fork=False)
    assert desk.look() == []
    assert desk.reasons == [f"The approval was taken back. {approval.NEW_PUSH}"]


def test_paused_repository(desk: Desk) -> None:
    """@relation(REV-088, scope=function)"""
    reviewed(desk)
    desk.world.service._control.paused_since = lambda _repository: 1.0  # type: ignore[method-assign]
    assert desk.look() == []


def test_missing_right_is_said_once(desk: Desk, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-012, scope=function)"""
    reviewed(desk)
    desk.fail = PlatformError("no permission", 403)
    caplog.set_level("INFO")
    assert desk.look() == []
    assert caplog.text.count("no permission") == 1


def test_first_review_is_looked_for_every_minute_despite_webhooks(desk: Desk) -> None:
    """No webhook tells of its end. Otherwise the approval could come ten minutes late.

    @relation(REV-088, scope=function)
    """
    service = desk.world.service
    desk.world.push(1, {"b.py": "b = 1\n"}, fork=False)
    service._woken_at["a/b"] = desk.world.now
    service.poll()
    assert [job.state for job in [desk.world.store.latest_job("a/b", 1)] if job] == ["waiting"]
    service.poll()
    assert "a/b" not in service._look_at


def test_checks_are_looked_for_every_minute_despite_webhooks(desk: Desk) -> None:
    """@relation(REV-011, scope=function)"""
    head = reviewed(desk)
    service = desk.world.service
    desk.checks = {"Tests": "running"}
    service._woken_at["a/b"] = desk.world.now
    service.poll()
    assert "a/b" not in service._look_at
    desk.checks = {"Tests": "passed"}
    service.poll()
    assert [item.commit for item in desk.given] == [head]
    assert "a/b" in service._look_at


@pytest.mark.parametrize(("path", "expected"), [
    (".github/workflows/ci.yml", True), (".GitHub/x", True), ("a/.github/x", False), (".clawdigger.yml", True),
    ("CODEOWNERS", True), ("docs/CODEOWNERS", True), ("src/CODEOWNERS", False),
    ("migrations/1.py", True), ("app/db/migrations/v/1.py", True), ("migrations.py", False),
    ("x.sql", True), ("a/b.sql", True), ("a/b.sqlite", False), ("a/b\n.tf", True), ("clawdigger/yml", False),
])
def test_patterns(path: str, expected: bool) -> None:
    """@relation(REV-129, scope=function)"""
    assert approval.matches(path, NOT_APPROVED) is expected


@pytest.mark.parametrize("pattern", [
    "docs", "docs/*", "docs/**", "**/x.md", "**/docs/*.md", "*.md", "docs/[a-x]*", "docs/[!a]*", "docs/\\*", "?ocs/x.md", "**", "docs/[[:lower:]]*"])
def test_patterns_cover_what_git_ignores(repo: Path, pattern: str) -> None:  # noqa: F811
    """@relation(REV-129, scope=function)"""
    commit(repo, dict.fromkeys(["docs/x.md", "docs/a/b.md", "x.md", "a/docs/y.md", "docs/*", "docs/a.md"], "x\n"))
    listed = git(repo, "-c", "core.quotepath=off", "ls-files", "--", f":(glob){pattern}").splitlines()
    assert listed
    assert all(approval.matches(path, [pattern]) for path in listed)


def test_unusable_pattern_leaves_it_to_a_person() -> None:
    """@relation(REV-129, scope=function)"""
    assert approval.matches("x", ["[z-a]"])


def test_settings() -> None:
    """@relation(REV-012, REV-129, scope=function)"""
    small = "github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\n"
    server = installation(small)
    assert (server.review.approve, server.review.not_approved) == (False, NOT_APPROVED)
    own = for_repository(server, "approve: {enabled: true, not_files: [docs/**]}\n")
    assert (own.approve, own.not_approved) == (True, ("docs/**",))
    everywhere = installation(f"{small}review: {{approve: {{enabled: true}}}}\n")
    assert for_repository(everywhere, "language: German\n").approve
    assert not for_repository(everywhere, "approve: {enabled: false}\n").approve


def test_reasons_have_a_translation() -> None:
    """Those that people read. Nothing is taken back for "wait"."""
    source = Path(approval.__file__).read_text(encoding="utf-8")
    known = [text for text in texts._GERMAN if f'"{text}"' in source]
    assert len(known) == source.count('Decision("no", "') + 1 - 1  # NEW_PUSH, one reason stands twice


class Server:
    """Answers of GitHub about one commit."""

    def __init__(self, suites: list[dict[str, Any]], runs: list[dict[str, Any]], statuses: list[dict[str, Any]],
                 rights: tuple[str, ...] = ("checks", "statuses")) -> None:
        self.found = {"check-suites": {"check_suites": suites}, "check-runs": {"check_runs": runs},
                      "status": {"state": "pending", "statuses": statuses}}
        self.rights = rights
        self.calls: list[tuple[str, str, Any]] = []

    def __call__(self, method: str, address: str, _headers: dict[str, str], body: bytes | None) -> Any:
        path, sent = address.removeprefix("https://api.github.com/repos/a/b"), json.loads(body or b"null")
        if path.endswith("/access_tokens"):
            if any(right in ("checks", "statuses") and right not in self.rights for right in sent["permissions"]):
                raise PlatformError("not granted", 422)
            return {"token": "x", "expires_at": "2099-01-01T00:00:00Z"}
        self.calls.append((method, path, sent))
        if "/commits/" in path:
            return self.found[path.split("/")[3].split("?")[0]]
        if "/files?" in path:
            page = int(path.rpartition("=")[2])
            return [{"filename": f"{page}-{n}", "previous_filename": "old"} for n in range(100 if page < 3 else 1)]
        if "/reviews?" in path:
            return [{"id": n, "user": {"login": BOT}, "body": "x", "state": state, "commit_id": "c"}
                    for n, state in enumerate(("COMMENTED", "APPROVED", "DISMISSED"))]
        return {"id": 5}


@pytest.fixture(scope="module")
def key() -> str:
    return rsa.generate_private_key(65537, 2048).private_bytes(
        serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()).decode()


ACTIONS, OWN, OTHER = ({"id": 15368, "slug": "github-actions"}, {"id": 7, "slug": "digger"}, {"id": 9, "slug": "codecov"})


def suite(app: dict[str, Any], count: int, status: str = "completed", conclusion: str | None = "success") -> dict[str, Any]:
    return {"id": 1, "app": app, "latest_check_runs_count": count, "status": status, "conclusion": conclusion}


def run(number: int, name: str, conclusion: str | None, app: dict[str, Any] = ACTIONS) -> dict[str, Any]:
    return {"id": number, "name": name, "app": app, "status": "completed" if conclusion else "in_progress",
            "conclusion": conclusion}


@pytest.mark.parametrize(("suites", "runs", "statuses", "states"), [
    ([suite(OTHER, 0, "queued", None), suite(OWN, 1, "queued", None)], [run(1, "ClawDigger", None, OWN)], [], []),
    ([suite(ACTIONS, 2)], [run(1, "Tests", "success"), run(2, "Release", "skipped")], [], ["passed", "skipped"]),
    ([suite(ACTIONS, 1, "in_progress", None)], [run(1, "Tests", "success")], [], ["passed", "running"]),
    ([suite(ACTIONS, 0, conclusion="action_required")], [], [], ["failed"]),
    ([], [run(1, "Tests", "timed_out"), run(2, "Tests", "success")], [], ["failed", "passed"]),
    ([], [run(1, "Tests", "cancelled"), run(2, "Tests", "success")], [], ["failed", "passed"]),  # perhaps of another workflow
    ([], [], [{"context": "a", "state": "success"}, {"context": "b", "state": "error"},
              {"context": "c", "state": "pending"}], ["failed", "passed", "running"]),
])
def test_checks_of_github(key: str, suites: Any, runs: Any, statuses: Any, states: list[str]) -> None:
    """@relation(REV-011, scope=function)"""
    github = GitHub("https://github.com", 7, key, Server(suites, runs, statuses))
    assert sorted(github.ci("a/b", "c").values()) == states


def test_requests_to_github(key: str) -> None:
    """@relation(REV-011, REV-012, scope=function)"""
    server = Server([], [], [], rights=("checks",))
    github = GitHub("https://github.com", 7, key, server)
    assert github.ci("a/b", "c") == {}  # without the right for statuses
    assert github.approvals("a/b", 3) == [Approval(1, BOT, "x", "c", True), Approval(2, BOT, "x", "c", False)]
    assert len(github.changed_files("a/b", 3)) == 402
    github.approve("a/b", 3, "c", "text")
    github.dismiss("a/b", 3, 4, "why")
    assert [call for call in server.calls if call[0] != "GET"] == [
        ("POST", "/pulls/3/reviews", {"event": "APPROVE", "body": "text", "commit_id": "c"}),
        ("PUT", "/pulls/3/reviews/4/dismissals", {"message": "why"})]
    with pytest.raises(PlatformError, match="Checks: Read and write") as error:
        GitHub("https://github.com", 7, key, Server([], [], [], rights=())).ci("a/b", "c")
    assert error.value.status == 403


def test_too_many_files_are_an_error(key: str) -> None:
    """@relation(REV-129, scope=function)"""
    def server(_method: str, address: str, *_more: Any) -> Any:
        return [{"filename": "x"}] * 100 if "/files?" in address else {
            "id": 5, "token": "x", "expires_at": "2099-01-01T00:00:00Z"}

    with pytest.raises(PlatformError, match="too many entries"):
        GitHub("https://github.com", 7, key, server).changed_files("a/b", 3)


@pytest.mark.parametrize(("source", "fork"), [({"id": 1}, False), ({"id": 2}, True), (None, True)])
def test_fork_is_recognised(key: str, source: Any, fork: bool) -> None:
    """@relation(REV-011, scope=function)"""
    pull = {"number": 1, "head": {"sha": "h", "repo": source}, "base": {"sha": "b", "ref": "main", "repo": {"id": 1}},
            "title": "T", "state": "open"}

    def server(_method: str, address: str, *_more: Any) -> Any:
        return pull if "/pulls/" in address else {"id": 5, "token": "x", "expires_at": "2099-01-01T00:00:00Z"}

    assert GitHub("https://github.com", 7, key, server).pull("a/b", 1).fork is fork
