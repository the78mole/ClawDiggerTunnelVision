"""Tests for the service: GitHub App, queue, limits, checkers in their own process."""

from __future__ import annotations

import json
import os
import sqlite3
import subprocess
import threading
import time
from collections.abc import Callable, Iterator
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from dataclasses import replace
from datetime import UTC, datetime
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import jwt
import pytest
from anthropic.types import Message
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from test_review import FakeProvider, commit, decision, finding, git

from clawdigger import analysers, checkers, cli, limits, mirror, site
from clawdigger import service as service_module
from clawdigger import store as store_module
from clawdigger.analysers import NotInstalledError, OutputError
from clawdigger.control import Control
from clawdigger.github import GitHub
from clawdigger.platform import Access, PlatformError, Pull, Spoken
from clawdigger.provider import Answer, BatchProvider, ProviderError, Usage
from clawdigger.service import Service
from clawdigger.settings import Limits, Settings, installation
from clawdigger.store import Store, StoreError

CONFIG = "github: {{app_id: 1, private_key_file: /k}}\nrepositories: [a/b]\ndata: {data}\ncontrol: {data}/control\nquiet_minutes: 5\n"
NONE: dict[str, Any] = {"findings": []}
DAY = 24 * 3600.0


class FakeGitHub:
    """Answers from memory, and git fetches from a local folder."""

    def __init__(self, origin: Path) -> None:
        self.origin = origin
        self.pulls: list[Pull] = []
        self.groups = {1: "maintainers", 2: "collaborators"}
        self.asked: list[int] = []

    def access(self, _repository: str) -> Access:
        return Access(self.origin.as_uri(), "x", "secret")

    def open_pulls(self, _repository: str) -> list[Pull]:
        return [pull for pull in self.pulls if pull.open]

    def pull(self, _repository: str, number: int) -> Pull:
        return next(pull for pull in self.pulls if pull.number == number)

    def file(self, _repository: str, path: str) -> str | None:
        return git(self.origin, "show", f"main:{path}") if path in git(self.origin, "ls-tree", "-r", "--name-only", "main").split("\n") else None

    def newest_commit(self, _repository: str, branch: str) -> str:
        return git(self.origin, "rev-parse", branch)

    def default_commit(self, _repository: str) -> str:
        return git(self.origin, "rev-parse", "main")

    def spoken(self, _repository: str, _since: str) -> list[Spoken]:
        return []

    def group(self, _repository: str, _login: str, account: int) -> str:
        self.asked.append(account)
        return self.groups.get(account, "outside")


def answer(data: dict[str, Any] | None = None) -> Message:
    """What the model sends: the result, or without ``data`` a wish to read a file."""
    block = {"type": "text", "text": json.dumps(data)} if data else {
        "type": "tool_use", "id": "t1", "name": "read_file",
        "input": {"path": "b.py", "first_line": None, "last_line": None}}
    return Message.model_validate({
        "id": "m", "type": "message", "role": "assistant", "model": "claude-sonnet-5-6", "content": [
            {"type": "thinking", "thinking": "", "signature": "s"}, block],
        "stop_reason": "end_turn" if data else "tool_use", "stop_sequence": None,
        "usage": {"input_tokens": 100_000, "output_tokens": 0}})


class FakeBatches:
    """Plays the client of Anthropic. A batch ends when the test says so."""

    def __init__(self) -> None:
        self.messages = self.batches = self
        self.sent: list[dict[str, Any]] = []
        self.direct: list[dict[str, Any]] = []
        self.states: list[str] = []
        self.answers: list[Any] = []  # a message, or the type of another result

    def create(self, requests: list[dict[str, Any]]) -> Any:
        self.sent.append(json.loads(json.dumps(requests[0]["params"], default=lambda block: block.to_dict())))
        self.states.append("in_progress")
        return SimpleNamespace(id=str(len(self.states) - 1))

    def retrieve(self, number: str) -> Any:
        return SimpleNamespace(processing_status=self.states[int(number)])

    def cancel(self, number: str) -> Any:
        self.states[int(number)] = "canceling"
        return self.retrieve(number)

    def results(self, number: str) -> Any:
        assert self.states[int(number)] == "ended"
        found = self.answers.pop(0)
        if isinstance(found, str):
            error = SimpleNamespace(error=SimpleNamespace(message="bad"))
            return iter([SimpleNamespace(result=SimpleNamespace(type=found, error=error))])
        return iter([SimpleNamespace(result=SimpleNamespace(type="succeeded", message=found))])

    @contextmanager
    def stream(self, **request: Any) -> Iterator[Any]:
        self.direct.append(json.loads(json.dumps(request, default=lambda block: block.to_dict())))
        yield SimpleNamespace(get_final_message=lambda: self.answers.pop(0))


class World:
    def __init__(self, folder: Path, config: str = "") -> None:
        self.origin = folder / "origin" / "a" / "b.git"
        self.origin.mkdir(parents=True)
        git(self.origin, "init", "-q", "-b", "main")
        git(self.origin, "config", "uploadpack.allowAnySHA1InWant", "true")
        commit(self.origin, {"a.py": "a = 1\n"})
        self.settings: Settings = installation(CONFIG.format(data=folder / "data") + config)
        (folder / "data").mkdir()
        self.github = FakeGitHub(self.origin)
        self.now = 1_800_000_000.0
        self.store = Store(folder / "data" / "clawdigger.sqlite3")
        self.answers: list[Any] = []
        self.models: list[str] = []
        self.batches = FakeBatches()
        self.service = Service(self.settings, self.github, self.store, self.provider, lambda: self.now)  # type: ignore[arg-type]
        self.service.poll()  # sees the repository for the first time

    def provider(self, model: str, _effort: str, on_usage: Callable[[Usage], None], conversation: Any = None,
                 hurry: bool = False) -> Any:
        world = self
        if conversation:
            return BatchProvider(model, "medium", conversation, hurry, client=self.batches, on_usage=on_usage)

        class Provider(FakeProvider):
            before_request = staticmethod(lambda: None)

            def ask(self, *args: Any) -> Answer:
                self.before_request()
                answer = world.answers.pop(0)
                on_usage(Usage(input=100_000, calls=1))
                if isinstance(answer, BaseException):
                    raise answer
                return Answer(answer, Usage(input=100_000, calls=1))

        self.models.append(model)
        provider = Provider()
        provider.model = model
        return provider

    def push(self, number: int, files: dict[str, str], author: int = 1, **more: Any) -> str:
        """A pull request with one more commit on its branch."""
        branch = f"pr{number}"
        exists = git(self.origin, "branch", "--list", branch)
        git(self.origin, "checkout", "-q", *([branch] if exists else ["-b", branch, "main"]))
        head = commit(self.origin, files)
        git(self.origin, "checkout", "-q", "main")
        values = {"number": number, "head": head, "base": git(self.origin, "rev-parse", "main"), "base_branch": "main",
                  "title": "T", "body": "", "draft": False, "open": True, "author": f"user{author}",
                  "author_id": author, "conflict": False} | more
        self.github.pulls = [p for p in self.github.pulls if p.number != number] + [Pull(**values)]
        return head

    def round(self, minutes: float = 6) -> None:
        self.service.poll()
        self.now += minutes * 60
        while self.service.work():
            pass

    def states(self) -> list[tuple[int, str]]:
        return [(job.number, job.state) for job in reversed(self.store.jobs())]


@pytest.fixture
def world(tmp_path: Path) -> World:
    return World(tmp_path)


def test_new_pull_request_is_reviewed_once(world: World) -> None:
    """@relation(REV-001, REV-014, REV-022, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [{"findings": [finding()]}, NONE, NONE, {"decisions": [decision(1, "keep")]}]
    world.round()
    assert world.states() == [(1, "done")]
    found = world.store.review(world.store.jobs()[0].id)
    assert (found["lines"], round(found["dollars"], 2)) == (1, 0.80)
    assert "[high] T" in found["text"]
    assert sum(dollars for _at, dollars in world.store.spent()) == pytest.approx(0.80)
    world.round()
    assert world.states() == [(1, "done")]


OPEN = {"number": 1, "state": "open", "reason": "still there", "path": "b.py", "line": 2}
FIXED = OPEN | {"state": "fixed", "reason": "gone"}


def review_of(world: World, job: int) -> dict[str, Any]:
    found = world.store.review(job)
    assert found is not None
    return json.loads(found["data"])


def first_review(world: World) -> str:
    """One finding in ``b.py`` stands."""
    head = world.push(1, {"b.py": "a = 1\n", "c.py": "c = 1\n"})
    world.answers = [{"findings": [finding()]}, NONE, NONE, {"decisions": [decision(1, "keep")]}]
    world.round()
    return head


def test_push_after_a_review(world: World) -> None:
    """@relation(REV-001, REV-005, scope=function)"""
    first = first_review(world)
    world.push(1, {"b.py": "x = 0\na = 1\n"})
    world.answers = [{"findings": [finding(title="New")]}, {"decisions": [decision(1, "keep")], "earlier": [OPEN]}]
    world.round()
    assert world.states() == [(1, "done"), (1, "done")]
    data = review_of(world, 2)
    assert (data["since"], data["reviewed_lines"], data["fixed"]) == (first, 1, [])
    assert [(f["title"], f["line"], f["origin"]) for f in data["findings"]] == [
        ("New", 1, None), ("T", 2, {"job": 1, "number": 0, "path": "b.py", "line": 1})]
    world.push(1, {"c.py": "c = 2\n"})
    world.answers = [NONE, {"earlier": [FIXED | {"number": 2}]}]  # the first one stays without a decision
    world.round()
    data = review_of(world, 3)
    assert [(f["title"], f["origin"]["job"]) for f in data["findings"]] == [("New", 2)]
    assert [(item["finding"]["title"], item["reason"]) for item in data["fixed"]] == [("T", "gone")]
    assert data["base"] == git(world.origin, "rev-parse", "main")


def test_push_without_a_new_part(world: World) -> None:
    """@relation(REV-005, REV-014, scope=function)"""
    first = first_review(world)
    commit(world.origin, {"main.py": "m = 1\n"})
    git(world.origin, "checkout", "-q", "pr1")
    git(world.origin, "merge", "-q", "main")
    git(world.origin, "checkout", "-q", "main")
    world.push(1, {"uv.lock": "x\n"})  # with what came from the target branch
    world.round()
    assert world.states() == [(1, "done"), (1, "skipped")]
    assert "nothing new" in world.store.jobs()[0].reason
    git(world.origin, "checkout", "-q", "pr1")
    git(world.origin, "rm", "-q", "b.py")
    world.push(1, {"uv.lock": "y\n"})
    world.answers = [NONE, {"earlier": [FIXED]}]  # a deleted file can break others
    world.round()
    data = review_of(world, 3)
    assert (data["since"], data["findings"], len(data["fixed"])) == (first, [], 1)


def test_push_whose_earlier_commit_is_lost(world: World) -> None:
    """@relation(REV-005, scope=function)"""
    first = first_review(world)
    git(world.settings.data / "repositories" / "a" / "b.git", "update-ref", "-d", f"refs/commits/{first}")
    world.push(1, {"c.py": "c = 2\n"})
    world.answers = [NONE, NONE, NONE, {"earlier": [FIXED]}]
    world.round()
    data = review_of(world, 2)
    assert (data["since"], data["reviewed_lines"], len(data["fixed"])) == ("", 2, 1)


def test_commit_from_before_starts_no_review(world: World) -> None:
    first = first_review(world)
    world.push(1, {"c.py": "c = 2\n"})
    world.answers = [NONE, {"earlier": [OPEN]}]
    world.round()
    world.github.pulls = [replace(world.github.pulls[0], head=first)]
    world.round()
    assert world.states() == [(1, "done"), (1, "done")]


def test_reviews_after_a_push_can_be_switched_off(tmp_path: Path) -> None:
    """@relation(REV-005, scope=function)"""
    world = World(tmp_path, "review: {after_push: false}\n")
    first_review(world)
    world.push(1, {"c.py": "c = 2\n"})
    world.round()
    assert world.states() == [(1, "done"), (1, "skipped")]
    world.answers = [NONE, {"earlier": [OPEN]}]
    world.service.request("a/b", 1, force=False)
    world.round()
    assert world.states()[-1] == (1, "done")


def test_pull_requests_from_before_the_start_are_left_out(tmp_path: Path) -> None:
    """@relation(REV-013, scope=function)"""
    world = World(tmp_path)
    world.store._db.execute("DELETE FROM repositories")
    world.push(1, {"b.py": "a = 1\n"})
    world.round()
    world.push(1, {"b.py": "a = 2\n"})
    world.round()
    assert world.states() == []
    world.answers = [NONE] * 3
    world.service.request("a/b", 1, force=False)
    world.round()
    assert world.states() == [(1, "done")]


def test_push_during_the_quiet_time_replaces_the_job(world: World) -> None:
    """@relation(REV-022, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.round(minutes=3)
    head = world.push(1, {"b.py": "a = 2\n"})
    world.round(minutes=3)
    assert world.states() == [(1, "superseded"), (1, "waiting")]
    world.answers = [NONE] * 3
    world.round(minutes=3)
    assert world.states() == [(1, "superseded"), (1, "done")]
    assert world.store.jobs()[0].head == head


def test_only_allowed_people(tmp_path: Path) -> None:
    """@relation(REV-020, REV-031, scope=function)"""
    world = World(tmp_path, "people: {allow: [8], block: [1]}\nreview: {batch: []}\n")
    for number, author in ((1, 1), (2, 2), (3, 8), (4, 9)):
        world.push(number, {f"{number}.py": "a = 1\n"}, author=author)
    world.push(5, {"5.py": "a = 1\n"}, author=8, draft=True)
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "skipped"), (2, "skipped"), (3, "done"), (4, "skipped")]
    asked = len(world.github.asked)
    world.round()
    assert len(world.github.asked) == asked


def test_only_data_and_lock_files_are_skipped(world: World) -> None:
    """@relation(REV-015, scope=function)"""
    world.push(1, {"uv.lock": "x\n", "data/a.csv": "1\n"})
    world.round()
    assert world.states() == [(1, "skipped")]
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [NONE] * 3
    world.round()
    assert world.states()[-1] == (1, "done")


def test_settings_come_from_the_target_branch(world: World) -> None:
    """@relation(REV-018, REV-030, PROP-006, scope=function)"""
    commit(world.origin, {".clawdigger.yml": "clean_code: {enabled: false}\n"})
    world.push(1, {"b.py": "a = 1\n", ".clawdigger.yml": "enabled: false\n"})
    world.answers = [NONE] * 2
    world.round()
    assert world.states() == [(1, "done")]
    commit(world.origin, {".clawdigger.yml": "enabled: true\nclean_cod: 1\n"})
    world.push(2, {"c.py": "a = 1\n"})
    world.round()
    job = world.store.jobs()[0]
    assert (job.state, job.reason.split(",")[:2]) == ("refused", [".clawdigger.yml", " line 2: unknown setting 'clean_cod'"])


def close(world: World, number: int, is_open: bool = False) -> None:
    world.github.pulls = [replace(pull, open=is_open) if pull.number == number else pull for pull in world.github.pulls]


def test_merged_before_the_review_starts(world: World) -> None:
    """@relation(REV-045, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.push(2, {"c.py": "a = 1\n"})
    world.service.poll()
    git(world.origin, "merge", "-q", "--no-ff", "-m", "merge", "pr1")
    close(world, 1)
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "skipped"), (2, "done")]
    assert world.store.jobs()[1].reason == service_module.CLOSED
    assert world.answers == []


def test_closed_while_the_service_was_off(world: World) -> None:
    """The queue may go on before the first look at GitHub. @relation(REV-045, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    close(world, 1)
    world.now += 600
    assert world.service.work()
    assert world.states() == [(1, "skipped")]
    assert world.store.spent() == []


def test_opened_again_before_the_review(world: World) -> None:
    """@relation(REV-045, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    close(world, 1)
    world.round()
    close(world, 1, is_open=True)
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "done")]


def conflict(world: World, number: int, state: bool | None) -> None:
    world.github.pulls = [replace(pull, conflict=state) if pull.number == number else pull for pull in world.github.pulls]


def test_review_waits_for_the_end_of_a_merge_conflict(world: World) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=True)
    world.round()
    world.round()
    assert [(job.state, job.reason) for job in world.store.jobs()] == [("waiting", store_module.CONFLICT)]
    assert world.store.spent() == []
    target = commit(world.origin, {"main.py": "m = 1\n"})  # ends without a push
    conflict(world, 1, False)
    world.github.pulls = [replace(world.github.pulls[0], title="New title")]
    world.answers = [NONE] * 3
    world.round()
    job = world.store.jobs()[0]
    assert (job.state, job.reason, job.target, job.title) == ("done", "", target, "New title")


def test_push_that_solves_the_conflict(world: World) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=True)
    world.round()
    world.push(1, {"b.py": "a = 2\n"})
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "superseded"), (1, "done")]


def test_push_that_the_queue_sees_first(world: World) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=True)
    world.round()
    world.push(1, {"b.py": "a = 2\n"})
    world.now += 600
    assert world.service.work()  # before the next look at GitHub
    assert world.store.jobs()[0].reason == service_module.MOVED
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "skipped"), (1, "done")]


def test_draft_while_the_conflict_is_solved(world: World) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=True)
    world.round()
    ready = replace(world.github.pulls[0], conflict=False)
    world.github.pulls = [replace(ready, draft=True)]
    world.round()
    world.round()
    assert [(job.state, job.reason) for job in world.store.jobs()] == [("skipped", service_module.DRAFT)]
    target = commit(world.origin, {"main.py": "m = 1\n"})
    world.github.pulls = [replace(ready, title="New title")]
    world.answers = [NONE] * 3
    world.round()
    assert [(job.state, job.target, job.title) for job in world.store.jobs()] == [("done", target, "New title")]


def test_errors_during_a_long_conflict(world: World, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=True)
    world.round()

    def down(*_args: Any) -> Pull:
        raise PlatformError("down", 502)

    for _ in range(6):  # more than the attempts of one review
        with monkeypatch.context() as patch:
            patch.setattr(world.github, "pull", down)
            world.round()
        assert world.store.jobs()[0].attempts == 1
        world.round(minutes=60)
    assert [(job.reason, job.attempts) for job in world.store.jobs()] == [(store_module.CONFLICT, 0)]
    with monkeypatch.context() as patch:
        patch.setattr(world.github, "pull", down)
        world.round()
    target = commit(world.origin, {"main.py": "m = 1\n"})  # the conflict ends while GitHub is not reachable
    conflict(world, 1, False)
    world.answers = [NONE] * 3
    world.round(minutes=60)
    job = world.store.jobs()[0]
    assert (job.state, job.target) == ("done", target)


def test_no_wait_for_a_review_that_is_switched_off(tmp_path: Path) -> None:
    """@relation(REV-089, scope=function)"""
    world = World(tmp_path, "review: {after_push: false}\n")
    first_review(world)
    world.push(1, {"c.py": "c = 2\n"}, conflict=True)
    world.round()
    assert world.states() == [(1, "done"), (1, "skipped")]


def test_command_does_not_wait_for_the_conflict(world: World) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=True)
    world.round()
    world.service.request("a/b", 1, force=False)
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "superseded"), (1, "done")]


def test_conflict_is_not_known_yet(world: World) -> None:
    """@relation(REV-089, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, conflict=None)
    world.round()
    assert world.states() == [(1, "waiting")]
    conflict(world, 1, True)
    world.round(minutes=1)
    assert world.store.jobs()[0].reason == store_module.CONFLICT
    conflict(world, 1, None)
    world.round()
    assert world.store.jobs()[0].reason == store_module.CONFLICT
    world.answers = [NONE] * 3
    world.round(minutes=3)  # GitHub never tells, so the review comes all the same
    assert world.states() == [(1, "done")]


def test_requested_review_of_a_merged_pull_request(world: World) -> None:
    """@relation(REV-045, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    close(world, 1)
    world.service.request("a/b", 1, force=False)
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "done")]


def test_begun_review_is_finished_after_the_merge(world: World) -> None:
    """@relation(REV-025, REV-045, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [NONE, ProviderError("overloaded", Usage())]
    world.round()
    assert world.states() == [(1, "waiting")]
    close(world, 1)
    world.answers = [NONE] * 2
    world.round()
    assert world.states() == [(1, "done")]


def test_interrupted_review_continues_with_its_answers(world: World) -> None:
    """@relation(REV-022, REV-025, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [{"findings": [finding()]}, ProviderError("overloaded", Usage()), KeyboardInterrupt()]
    world.round()
    job = world.store.jobs()[0]
    assert (job.state, job.attempts, job.reason) == ("waiting", 1, "ProviderError: overloaded")
    world.now += 301
    with pytest.raises(KeyboardInterrupt):  # as if the computer went off
        world.service.work()
    assert world.states() == [(1, "running")]
    assert world.store.continue_interrupted() == 1
    world.answers = [NONE, NONE, {"decisions": [decision(1, "keep")]}]
    world.round(minutes=0)
    assert world.states() == [(1, "done")]
    assert world.answers == []
    assert len(world.store.spent()) == 6


def test_gives_up_after_the_last_attempt(world: World) -> None:
    """@relation(REV-022, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [ProviderError("broken", Usage())] * 9
    for _ in range(8):
        world.round(minutes=400)
    assert world.states() == [(1, "failed")]
    assert len(world.answers) == 9 - 1 - len(service_module.RETRIES)


def test_review_waits_for_the_window_and_force_does_not(tmp_path: Path) -> None:
    """@relation(REV-013, REV-026, REV-027, scope=function)"""
    world = World(tmp_path, "limits: {five_hours: 0.9}\n")
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [NONE] * 3
    world.round()
    begin = world.store.spent()[0][0]
    world.push(2, {"c.py": "a = 1\n"})
    world.round()
    job = world.store.jobs()[0]
    assert (job.state, job.ready_at) == ("waiting", begin + limits.FIVE_HOURS)
    world.answers = [NONE] * 6
    world.service.request("a/b", 1, force=True)
    world.round(minutes=1)
    assert world.states()[-1] == (1, "done")
    world.now = begin + limits.FIVE_HOURS
    world.round(minutes=0)
    assert world.states()[1] == (2, "done")
    world.push(3, {"d.py": "a = 1\n" * 5000})
    world.round()
    assert world.store.jobs()[0].state == "refused"
    assert "above the whole limit of 0.90 $" in world.store.jobs()[0].reason


def test_windows() -> None:
    """@relation(REV-013, scope=function)"""
    start = datetime(2026, 12, 30, tzinfo=UTC).timestamp()
    spent = [(start, 1.0), (start + 3600, 2.0), (start + 6 * 3600, 4.0)]
    five, week, month = limits.windows(Limits(month_starts_on=15), spent, start + 7 * 3600)
    assert (five.used, five.resets_at) == (4.0, start + 11 * 3600)
    assert (week.used, week.resets_at) == (7.0, start + 7 * DAY)
    assert (month.used, month.resets_at) == (7.0, datetime(2027, 1, 15, tzinfo=UTC).timestamp())
    five, week, month = limits.windows(Limits(month_starts_on=15), spent, start + 20 * DAY)
    assert [w.used for w in (five, week, month)] == [0.0, 0.0, 0.0]
    assert five.resets_at is None


def test_estimate_learns_from_finished_reviews() -> None:
    """@relation(REV-026, scope=function)"""
    first = limits.estimate("claude-sonnet-5-6", 500, [])
    assert limits.estimate("claude-opus-5-6", 500, []) == pytest.approx(2 * first)
    assert limits.estimate("claude-sonnet-5-6", 500, [(500, 2 * first)] * 3) == pytest.approx(2 * first)


def test_estimate_of_whole_repositories() -> None:
    """The first real one: 8,647 lines in five parts cost 2.60 $ in batches, 1.55 $ had been expected.

    @relation(REV-026, REV-052, scope=function)
    """
    lines = [1671, 1876, 1793, 1920, 1387]
    model = "claude-sonnet-5-6"
    assert sum(limits.estimate_part(model, count, []) for count in lines) / 2 == pytest.approx(2.60, rel=0.05)
    part = limits.estimate_part(model, 500, [])
    # The mean and not the median, because the parts are added up.
    assert limits.estimate_part(model, 500, [(500, part), (500, part), (500, 4 * part)]) == pytest.approx(2 * part)
    assert limits.estimate_part(model, 500, [(500, 4 * part)] * 2) == pytest.approx(part)


# Batch API ---------------------------------------------------------------------

OUTSIDE = "people: {authors: [maintainers, outside]}\n"


@pytest.fixture
def batched(tmp_path: Path) -> World:
    """A pull request from outside, whose first request waits in a batch."""
    world = World(tmp_path, OUTSIDE)
    world.push(1, {"b.py": "a = 1\n"}, author=9)
    world.round()
    assert world.states() == [(1, "batch")]
    return world


def test_review_from_outside_runs_in_batches(batched: World, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-037, REV-014, REV-022, scope=function)"""
    runs = []
    check = analysers.run
    monkeypatch.setattr(analysers, "run", lambda *a, **k: runs.append(1) or check(*a, **k))
    batched.round(minutes=1)
    assert (len(batched.batches.sent), runs) == (1, [])
    batched.batches.answers = [answer(), answer({"findings": [finding()]}), answer(NONE), answer(NONE),
                               answer({"decisions": [decision(1, "keep")]})]
    for number in range(5):
        assert batched.states() == [(1, "batch")]
        batched.batches.states[number] = "ended"
        # Everything the service needs is in its database.
        batched.service = Service(batched.settings, batched.github, batched.store, batched.provider,  # type: ignore[arg-type]
                                  lambda: batched.now)
        batched.round(minutes=1)
    assert batched.states() == [(1, "done")]
    sent = batched.batches.sent
    assert sent[1]["messages"][0] == sent[0]["messages"][0]
    assert sent[1]["messages"][1]["content"] == [block.to_dict() for block in answer().content]
    assert "a = 1" in sent[1]["messages"][2]["content"][0]["content"]
    # The same start in every request, otherwise the cache would not help.
    assert len({json.dumps(request["messages"][0]["content"][0]) for request in sent}) == 1
    assert sent[0]["cache_control"] == {"type": "ephemeral", "ttl": "1h"}
    assert batched.batches.direct == []
    assert batched.store.review(1)["dollars"] == pytest.approx(5 * 0.1)
    assert sum(dollars for _at, dollars in batched.store.spent()) == pytest.approx(5 * 0.1)
    assert batched.store.earlier_reviews("claude-sonnet-5-6") == []


def test_request_takes_a_review_out_of_the_batch(batched: World) -> None:
    """@relation(REV-038, REV-014, scope=function)"""
    assert batched.service.request("a/b", 1, force=False) == 1
    batched.batches.answers = [answer(NONE), answer(NONE), answer(NONE)]
    batched.round(minutes=0)
    assert batched.states() == [(1, "done")]
    assert (len(batched.batches.sent), len(batched.batches.direct)) == (1, 3)
    assert batched.store.review(1)["dollars"] == pytest.approx(3 * 0.2)
    # The model may have answered before the batch was taken back.
    batched.round(minutes=1)
    assert batched.batches.states == ["canceling"]
    batched.batches.states[0] = "ended"
    batched.batches.answers = [answer(NONE)]
    batched.round(minutes=1)
    assert sum(dollars for _at, dollars in batched.store.spent()) == pytest.approx(3 * 0.2 + 0.1)
    assert batched.store.cancelled() == []


def test_batches_end_after_a_day(batched: World) -> None:
    """@relation(PROP-012, scope=function)"""
    batched.round(minutes=23 * 60)
    assert (batched.states(), batched.batches.direct) == ([(1, "batch")], [])
    batched.batches.answers = [answer(NONE), answer(NONE), answer(NONE)]
    batched.round(minutes=61)
    assert (batched.states(), len(batched.batches.direct)) == ([(1, "done")], 3)


def test_expired_batch_goes_on_at_once(batched: World) -> None:
    """@relation(REV-022, scope=function)"""
    batched.batches.states[0] = "ended"
    batched.batches.answers = ["expired", answer(NONE)]
    batched.round(minutes=1)
    assert (len(batched.batches.direct), len(batched.batches.sent)) == (1, 2)


def test_review_in_batches_keeps_its_model(batched: World) -> None:
    """@relation(REV-014, REV-022, scope=function)"""
    batched.settings = replace(batched.settings, models=("claude-opus-5-6",),
                               review=replace(batched.settings.review, model="claude-opus-5-6"))
    batched.service = Service(batched.settings, batched.github, batched.store, batched.provider,  # type: ignore[arg-type]
                              lambda: batched.now)
    batched.batches.states[0] = "ended"
    batched.batches.answers = [answer(NONE)]
    batched.round(minutes=1)
    assert [request["model"] for request in batched.batches.sent] == ["claude-sonnet-5-6"] * 2


def test_new_push_does_not_replace_a_review_in_batches(batched: World) -> None:
    """@relation(REV-022, scope=function)"""
    batched.push(1, {"b.py": "a = 2\n"}, author=9)
    batched.round()
    assert batched.states() == [(1, "batch")]


def test_failed_batches_do_not_repeat_forever(batched: World) -> None:
    """@relation(REV-022, scope=function)"""
    batched.batches.answers = ["errored"] * 9
    for _ in range(20):
        batched.batches.states = ["ended"] * len(batched.batches.states)
        batched.round(minutes=400)
        if batched.states() == [(1, "failed")]:
            break
        batched.store._db.execute("UPDATE jobs SET batch_since = ?", (batched.now,))
    assert batched.states() == [(1, "failed")]
    assert "bad" in batched.store.jobs()[0].reason


def test_who_gets_batches(tmp_path: Path) -> None:
    """@relation(REV-037, REV-038, scope=function)"""
    world = World(tmp_path, OUTSIDE)
    commit(world.origin, {".clawdigger.yml": "batch: [maintainers]\n"})
    world.push(1, {"b.py": "a = 1\n"}, author=1)
    world.push(2, {"c.py": "a = 1\n"}, author=9)
    world.answers = [NONE] * 3
    world.round()
    assert world.states() == [(1, "batch"), (2, "done")]
    world.answers = [NONE] * 3
    world.push(3, {"d.py": "a = 1\n"}, author=1, draft=True)
    world.service.request("a/b", 3, force=False)
    world.round()
    assert world.states()[-1] == (3, "done")


def test_waiting_batches_count_for_the_limits(tmp_path: Path) -> None:
    """@relation(REV-013, scope=function)"""
    world = World(tmp_path, OUTSIDE + "limits: {five_hours: 0.8}\n")
    for number in (1, 2, 3):
        world.push(number, {f"{number}.py": "a = 1\n"}, author=9)
    world.round()
    assert world.states() == [(1, "batch"), (2, "batch"), (3, "waiting")]
    # Nothing is spent yet, so the third one looks again soon and not after the window.
    world.store.finish(world.store.jobs()[2], "failed")
    world.round(minutes=11)
    assert world.states() == [(1, "failed"), (2, "batch"), (3, "batch")]


def test_database_of_the_first_version_is_extended(tmp_path: Path) -> None:
    """@relation(REV-022, scope=function)"""
    old = sqlite3.connect(tmp_path / "old")
    old.executescript(store_module._SCHEMAS[0] + "PRAGMA user_version = 1;")
    old.execute("INSERT INTO jobs (repository, number, head, target, title, description, state, created, ready_at) "
                "VALUES ('a/b', 1, 'h', 't', 'T', '', 'waiting', 1, 1)")
    old.commit()
    old.close()
    job = Store(tmp_path / "old").next_job(2)
    assert job is not None and (job.number, job.author_group, job.batch_since) == (1, "", None)


def test_review_in_a_batch_survives_the_new_tables(tmp_path: Path) -> None:
    """Version 12 gives answers and conversations a part. @relation(REV-022, REV-073, scope=function)"""
    old = sqlite3.connect(tmp_path / "old")
    old.executescript("".join(store_module._SCHEMAS[:11]) + "PRAGMA user_version = 11;")
    old.execute("INSERT INTO jobs (repository, number, head, target, title, description, state, created, ready_at, batch_since) "
                "VALUES ('a/b', 1, 'h', 't', 'T', '', 'batch', 1, 1, 1)")
    old.execute("INSERT INTO answers VALUES (1, 1, '{}', '{}')")
    old.execute("INSERT INTO conversations VALUES (1, 'talk')")
    old.commit()
    old.close()
    store = Store(tmp_path / "old")
    job = store.next_job(2)
    assert job is not None
    assert (store.conversation(job), store.answer(job, 1), store.answer(job, 1, part=1)) == ("talk", Answer({}, Usage()), None)


# GitHub App ------------------------------------------------------------------


@pytest.fixture(scope="module")
def key() -> tuple[str, Any]:
    private = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    text = private.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.TraditionalOpenSSL,
                                 serialization.NoEncryption()).decode()
    return text, private.public_key()


class FakeSend:
    def __init__(self, answers: dict[str, Any]) -> None:
        self.answers = {
            "/repos/a/b/installation": {"id": 5},
            "/app/installations/5/access_tokens": {"token": "t", "expires_at": "2099-01-01T00:00:00Z"},
        } | answers
        self.calls: list[tuple[str, str, dict[str, str], bytes | None]] = []

    def __call__(self, method: str, address: str, headers: dict[str, str], body: bytes | None) -> Any:
        self.calls.append((method, address, headers, body))
        answer = self.answers[address.removeprefix("https://api.github.com")]
        if isinstance(answer, Exception):
            raise answer
        return answer


def test_app_asks_for_reading_rights_only(key: tuple[str, Any]) -> None:
    """@relation(REV-019, scope=function)"""
    send = FakeSend({"/repos/a/b/pulls/1": {"number": 1, "state": "open", "title": "T", "user": None,
                                           "head": {"sha": "1"}, "base": {"sha": "2", "ref": "main"}}})
    github = GitHub("https://github.com", 7, key[0], send)
    assert github.pull("a/b", 1).author_id == 0
    assert github.pull("a/b", 1).conflict is None
    assert [call[0] for call in send.calls] == ["GET", "POST", "GET", "GET"]
    proof = send.calls[0][2]["Authorization"].removeprefix("Bearer ")
    assert jwt.decode(proof, key[1], ["RS256"])["iss"] == "7"
    assert b'"repositories": ["b"]' in send.calls[1][3]
    assert b"write" not in send.calls[1][3]
    assert send.calls[2][2]["Authorization"] == "Bearer t"


@pytest.mark.parametrize(("mergeable", "expected"), [(True, False), (False, True), (None, None)])
def test_conflict_as_github_tells_it(key: tuple[str, Any], mergeable: bool | None, expected: bool | None) -> None:
    """@relation(REV-089, scope=function)"""
    send = FakeSend({"/repos/a/b/pulls/1": {"number": 1, "state": "open", "title": "T", "user": None, "mergeable": mergeable,
                                           "head": {"sha": "1"}, "base": {"sha": "2", "ref": "main"}}})
    assert GitHub("https://github.com", 7, key[0], send).pull("a/b", 1).conflict is expected


def test_own_github_server(key: tuple[str, Any]) -> None:
    """@relation(REV-035, scope=function)"""
    settings = installation(CONFIG.format(data="/d").replace("}\n", ", url: 'https://git.example.com'}\n"))
    calls = []

    def send(_method: str, address: str, _headers: dict[str, str], _body: bytes | None) -> Any:
        calls.append(address)
        return {"id": 5, "token": "t", "expires_at": "2099-01-01T00:00:00Z"}

    access = GitHub(settings.url, 7, key[0], send).access("a/b")
    assert access == Access("https://git.example.com/a/b.git", "x-access-token", "t")
    assert calls[0] == "https://git.example.com/api/v3/repos/a/b/installation"
    assert installation(CONFIG.format(data="/d")).url == "https://github.com"


@pytest.mark.parametrize(("answer", "group"), [
    ({"role_name": "admin", "permission": "admin", "user": {"id": 3}}, "maintainers"),
    ({"role_name": "maintain", "permission": "write", "user": {"id": 3}}, "maintainers"),
    ({"role_name": "triage", "permission": "read", "user": {"id": 3}}, "collaborators"),
    ({"role_name": "own role", "permission": "write", "user": {"id": 3}}, "collaborators"),
    ({"role_name": "read", "permission": "read", "user": {"id": 3}}, "outside"),
    ({"role_name": "admin", "permission": "admin", "user": {"id": 4}}, "outside"),
    (PlatformError("not found", 404), "outside"),
])
def test_group_by_role(key: tuple[str, Any], answer: Any, group: str) -> None:
    """@relation(PROP-007, scope=function)"""
    send = FakeSend({"/repos/a/b/collaborators/x%5Bbot%5D/permission": answer})
    assert GitHub("https://github.com", 7, key[0], send).group("a/b", "x[bot]", 3) == group


def test_wrong_key_is_named() -> None:
    """@relation(REV-019, scope=function)"""
    with pytest.raises(PlatformError, match="private key"):
        GitHub("https://github.com", 7, "nonsense", FakeSend({})).token("a/b")


def test_git_gets_no_keys_and_the_token_is_in_no_argument(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-019, scope=function)"""
    calls = []

    def run(command: list[str], **more: Any) -> subprocess.CompletedProcess[str]:
        calls.append((command, more["env"]))
        return subprocess.CompletedProcess(command, 1 if "show-ref" in command else 0, "", "")

    monkeypatch.setenv("ANTHROPIC_API_KEY", "top secret")
    monkeypatch.setattr(mirror.subprocess, "run", run)
    mirror.fetch(tmp_path / "x.git", Access("https://github.com/a/b.git", "x", "token123"), ["1" * 40])
    assert calls[-1][1]["GIT_CONFIG_VALUE_0"].startswith("Authorization: Basic ")
    for command, environment in calls:
        assert "ANTHROPIC_API_KEY" not in environment
        assert not any("token123" in part or "Basic" in part for part in command)


# Checkers and command line -----------------------------------------------------


def test_checkers_behind_a_socket(tmp_path: Path) -> None:
    """@relation(PROP-001, scope=function)"""
    path = Path(os.path.relpath(tmp_path / "s"))
    with pytest.raises(OutputError, match="does not answer"):
        checkers.remote(path)(analysers.ANALYSERS[0], {})
    threading.Thread(target=checkers.serve, args=(path,), daemon=True).start()
    for _ in range(100):
        if path.exists():
            break
        time.sleep(0.02)
    time.sleep(0.05)
    syntax = next(analyser for analyser in analysers.ANALYSERS if analyser.name == "syntax")
    assert path.stat().st_mode & 0o777 == 0o660  # the service is another user in the same group
    check = checkers.remote(path)
    assert check(syntax, {"ü\udcff.json": b"{\n", "b.json": b"{}"}) == analysers.check_here(syntax, {"ü\udcff.json": b"{\n"})
    with pytest.raises(OutputError, match="unsafe path"):
        check(syntax, {"../x.json": b"{"})


def test_missing_analyser_behind_the_socket(monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(PROP-001, scope=function)"""
    def missing(*_: Any) -> None:
        raise NotInstalledError("x")

    monkeypatch.setattr(analysers, "check_here", missing)
    assert checkers._answer(b'{"number": 0, "files": {}}') == {"missing": True}
    assert "error" in checkers._answer(b"nonsense")


def test_database_of_another_version_is_refused(tmp_path: Path) -> None:
    """@relation(REV-021, scope=function)"""
    store = Store(tmp_path / "x")
    store._db.execute("PRAGMA user_version = 99")
    store.close()
    with pytest.raises(StoreError, match="newer version"):
        Store(tmp_path / "x")


def test_commands_show_the_result(
    world: World, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """@relation(REV-014, REV-023, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"}, title="T\x1b[2J")
    world.answers = [NONE] * 3
    world.round()
    config = tmp_path / "c.yml"
    config.write_text(CONFIG.format(data=tmp_path / "data"), encoding="utf-8")
    assert cli.main(["status", "--config", str(config)]) == 0
    shown = capsys.readouterr().out
    assert "a/b#1" in shown
    assert "0.60 $, 1 lines" in shown
    world.push(2, {"c.py": "a = 1\n"})
    world.service.poll()
    job = world.store.latest_job("a/b", 2)
    assert job is not None
    world.store.postpone(job, world.now + 60, "limit: 0.50 $ are left")
    assert cli.main(["status", "--config", str(config)]) == 0
    shown = capsys.readouterr().out
    assert "0.50 $ are left" in shown and "limit: " not in shown
    assert cli.main(["show", "--config", str(config), "1"]) == 0
    assert "a/b#1 T?[2J" in capsys.readouterr().out
    assert cli.main(["show", "--config", str(config), "9"]) == 1
    assert cli.main(["status", "--healthy", "--config", str(config)]) == (0 if world.now > time.time() else 1)
    monkeypatch.setattr(cli, "_platform", lambda _settings: world.github)
    assert cli.main(["review", "--config", str(config), "a/b#1"]) == 0
    assert cli.main(["review", "--config", str(config), "a/c#1"]) == 2
    config.write_text("repositories: [a/b]\n", encoding="utf-8")
    assert cli.main(["status", "--config", str(config)]) == 2
    assert "c.yml, line 1: missing: github" in capsys.readouterr().err


def test_service_starts_and_stops(world: World) -> None:
    """@relation(REV-022, scope=function)"""
    stop = threading.Event()
    before = world.store.last_sign_of_life("poll")
    thread = threading.Thread(
        target=service_module.serve, args=(world.settings, world.github, world.provider, stop), daemon=True)
    thread.start()
    for _ in range(100):
        if world.store.last_sign_of_life("poll") != before and world.store.last_sign_of_life("work"):
            break
        time.sleep(0.05)
    stop.set()
    thread.join(10)
    assert not thread.is_alive()


def test_idle_service_leaves_open_web_pages_alone(world: World) -> None:
    """@relation(REV-092, scope=function)"""
    def state() -> object:
        return site._state_of(world.settings.data / "clawdigger.sqlite3", world.settings.control)

    assert not world.service.work()
    before = state()
    for _ in range(5):
        world.now += 5
        assert not world.service.work()
    assert state() == before
    world.now += service_module.SIGN_EVERY
    assert not world.service.work()
    assert state() != before


def test_every_analyser_has_a_sample(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    """@relation(REV-003, scope=function)"""
    tried = []
    monkeypatch.setattr(analysers, "check_here", lambda analyser, files: tried.append(analyser.name) or [])
    assert cli.main(["analysers"]) == 0
    assert tried == [analyser.name for analyser in analysers.ANALYSERS]

    def missing(*_: Any) -> None:
        raise NotInstalledError("x")

    monkeypatch.setattr(analysers, "check_here", missing)
    assert cli.main(["analysers"]) == 1
    assert "ruff (a.py): not installed" in capsys.readouterr().out


def test_people_by_name(tmp_path: Path, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-031, REV-058, PROP-042, scope=function)"""
    world = World(tmp_path, "people: {allow: [User8], block: [user1]}\nreview: {batch: []}\n")
    (tmp_path / "data" / "control").mkdir(parents=True, exist_ok=True)
    world.answers = [NONE] * 3
    world.push(1, {"1.py": "a = 1\n"}, author=1)
    world.push(2, {"2.py": "a = 1\n"}, author=8)
    world.round()
    assert world.states() == [(1, "skipped"), (2, "done")]
    control = world.service._control
    assert not control.is_listed(("user8",), 9, "user8")  # somebody else has taken the name
    assert "belonged to account 8 and now belongs to account 9" in caplog.text
    assert control.is_blocked(("user1",), 1, "new-name")
    assert control.is_blocked(("user1",), 5, "User1")
    assert control.is_blocked(("user1",), 5, "user5")
    assert not control.is_blocked(("user1",), 6, "user6")
    assert control.is_blocked(("user8",), 8, "old-owner")  # let in as user8, renamed, and only then blocked
    assert control.is_blocked(("user8",), 9, "user8")  # the name has let in account 8 before
    assert control.is_blocked(("user8",), 9, "new-name")
    assert control.is_blocked(("user8",), 8, "old-owner")  # and a second account does not lift that


def test_accounts_kept_at_the_same_time(tmp_path: Path) -> None:
    """@relation(PROP-042, scope=function)"""
    control = Control(tmp_path)
    for number in range(20):
        with ThreadPoolExecutor(8) as pool:
            assert all(pool.map(lambda _, n=number: control.is_listed(("mole",), 7, "mole") and control.is_listed(
                (f"m{n}",), 7, f"m{n}"), range(8)))
    assert len(list(tmp_path.iterdir())) == 21
