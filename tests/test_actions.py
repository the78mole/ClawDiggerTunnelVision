"""What programs ask for over the API and the MCP server, from the request to what the service makes of it."""

from __future__ import annotations

import json
import re
import threading
from dataclasses import replace
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
from starlette.testclient import TestClient
from test_review import commit, decision, finding
from test_service import NONE as NOTHING
from test_service import OUTSIDE, answer
from test_signin import HASH
from test_whole import Whole, end_batches

from clawdigger import actions, api, whole
from clawdigger.access import NONE, READ, WRITE, Creator, Rights, Token, Tokens
from clawdigger.actions import Action, Actions
from clawdigger.platform import PlatformError
from clawdigger.provider import BATCH_SHARE
from clawdigger.service import Service
from clawdigger.store import Store

MOLE = Creator("mole")
DAY = 24 * 3600
FOUND = [{"findings": [finding()]}, NOTHING, NOTHING, {"decisions": [decision(1, "keep")]}]  # costs 0.80 $


class Desk(Whole):
    """A service with its API, one token, and a program that uses it."""

    def __init__(self, folder: Path, config: str = "") -> None:
        for name in ("tokens", "actions"):
            (folder / name).mkdir()
        super().__init__(folder, f"tokens: {folder / 'tokens'}\nactions: {folder / 'actions'}\n"
                                 f"web: {{sign_in: {{password: {{name: mole, hash: '{HASH}'}}}}}}\n{config}")
        self.tokens, self.given = Tokens(folder / "tokens"), Actions(folder / "actions")
        self.token, self.secret = self.new_token(5.0)

    def new_token(self, budget: float, api: str = WRITE, mcp: str = NONE, repositories: tuple[str, ...] | None = None,
                  days: int = 90) -> tuple[Token, str]:
        return self.tokens.create("robot", Rights(api, mcp, False, repositories, budget), MOLE, self.now, self.now + days * DAY)

    def client(self, secret: str = "") -> TestClient:
        return TestClient(api.app(self.settings, lambda: self.now), base_url="http://127.0.0.1",
                          headers={"Authorization": f"Bearer {secret or self.secret}"})

    def send(self, method: str, path: str, secret: str = "", **body: Any) -> tuple[int, dict[str, Any]]:
        with self.client(secret) as client:
            answer = client.request(method, f"/api/v1/{path}", json=body if method == "POST" or body else None)
            return answer.status_code, answer.json()

    def ask(self, method: str, path: str, **body: Any) -> tuple[str, str, int | None]:
        """State, answer and review, after the service has looked."""
        status, given = self.send(method, path, **body)
        assert (status, given["state"]) == (202, "waiting"), given
        self.service.actions()
        assert self.given.waiting() == []
        found = self.send("GET", f"actions/{given['id']}")[1]
        return found["state"], found["answer"], found["review_id"]

    def spent(self) -> float:
        return round(self.store.token_spent(self.token.id, 0), 2)


@pytest.fixture
def desk(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Desk:
    monkeypatch.setattr(api, "PATIENCE", 0)
    monkeypatch.setattr(api, "LOOK", 0)
    monkeypatch.setattr(whole, "PART_LINES", 2)
    desk = Desk(tmp_path)
    commit(desk.origin, {"b.py": "b = 1\nbb = 2\n"})  # with a.py: two parts
    return desk


def test_pause_and_resume(desk: Desk) -> None:
    """@relation(REV-099, scope=function)"""
    assert desk.ask("PUT", "repositories/A/B/pause")[0] == "done"
    assert desk.control.paused_since("a/b") is not None
    desk.push(1, {"c.py": "c = 1\n"})
    state, answer, _ = desk.ask("POST", "repositories/a/b/pulls/1/reviews")
    assert (state, answer) == ("refused", "The repository is paused.")
    assert desk.ask("DELETE", "repositories/a/b/pause")[0] == "done"
    assert desk.control.paused_since("a/b") is None


def test_activate_and_deactivate(desk: Desk) -> None:
    """@relation(REV-099, scope=function)"""
    desk.github.branches = {"a/b": "main", "c/d": "main"}
    desk.github.installed = lambda: desk.github.branches  # type: ignore[attr-defined]
    assert desk.ask("POST", "repositories/search")[0] == "done"
    desk.service.update_repositories()
    assert desk.ask("PUT", "repositories/c/d/activation", write_on_github=False)[0] == "done"
    assert desk.control.activated() == {"c/d": "quiet"}
    assert desk.ask("PUT", "repositories/c/d/activation", write_on_github=True)[:2] == (
        "refused", "The repository is active already.")
    assert desk.ask("DELETE", "repositories/c/d/activation")[0] == "done"
    assert desk.control.activated() == {}
    assert desk.ask("DELETE", "repositories/a/b/activation")[0] == "refused"  # it stands in the settings


def test_review_of_a_pull_request_counts_for_the_budget(desk: Desk) -> None:
    """@relation(REV-099, REV-100, scope=function)"""
    desk.push(1, {"c.py": "c = 1\n"})
    state, answer, job = desk.ask("POST", "repositories/a/b/pulls/1/reviews")
    assert state == "done" and re.fullmatch(r"The review of commit [0-9a-f]{12} is ordered\.", answer)
    assert desk.ask("POST", "repositories/a/b/pulls/1/reviews") == ("done", "This review waits or runs already.", job)
    desk.answers = list(FOUND)
    desk.work()
    assert desk.send("GET", f"reviews/{job}")[1]["verdict"]
    assert desk.spent() == 0.80
    assert desk.send("GET", "status")[1]["access_token"] == {
        "name": "robot", "api": "write", "mcp": "none", "ends": datetime.fromtimestamp(desk.token.until, UTC).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "budget_dollars_per_month": 5.0, "used_dollars_this_month": 0.8}
    assert ("review", "token robot") in {(run.command, run.author) for run in desk.store.runs("a/b")}


def test_automatic_reviews_do_not_count(desk: Desk) -> None:
    """@relation(REV-100, scope=function)"""
    desk.push(1, {"c.py": "c = 1\n"})
    desk.answers = list(FOUND)
    desk.round()
    assert desk.states() == [(1, "done")]
    assert desk.spent() == 0


def test_waiting_review_starts_now(desk: Desk) -> None:
    """@relation(REV-072, scope=function)"""
    desk.push(1, {"c.py": "c = 1\n"})
    desk.service.poll()  # waits for further pushes
    job = desk.store.jobs()[0].id
    state, _, new = desk.ask("POST", f"reviews/{job}/start")
    assert state == "done"
    desk.answers = list(FOUND)
    desk.work()
    assert desk.store.job(new or 0).state == "done"  # type: ignore[union-attr]
    assert desk.spent() == 0.80
    assert desk.ask("POST", f"reviews/{new}/start")[0] == "refused"


def test_a_used_up_budget(desk: Desk) -> None:
    """A review can cost more than its estimate. Then nothing starts until the next month.

    @relation(REV-100, scope=function)
    """
    desk.push(1, {"c.py": "c = 1\n"})
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=0.01))
    _, _, job = desk.ask("POST", "repositories/a/b/pulls/1/reviews")
    desk.work()
    found = desk.store.job(job or 0)
    assert found and found.state == "refused" and "left in the budget of the access token" in found.reason
    assert desk.spent() == 0
    # Used up by something else
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=0.75))
    desk.answers = list(FOUND)
    assert desk.ask("POST", "repositories/a/b/pulls/1/reviews")[0] == "done"
    desk.work()
    assert desk.spent() == 0.80
    assert desk.ask("POST", "repositories/a/b/pulls/1/reviews")[:2] == (
        "refused", "The budget of this access token is used up for this month.")
    desk.now += 32 * DAY
    assert desk.ask("POST", "repositories/a/b/pulls/1/reviews")[0] == "done"


def test_a_token_that_ends_before_the_review_starts(desk: Desk) -> None:
    """@relation(REV-132, scope=function)"""
    desk.push(1, {"c.py": "c = 1\n"})
    _, _, job = desk.ask("POST", "repositories/a/b/pulls/1/reviews")
    desk.tokens.revoke(desk.token)
    desk.work()
    found = desk.store.job(job or 0)
    assert found and (found.state, found.reason) == ("refused", "the access token that asked for it does not hold any more")


def test_whole_repository(desk: Desk) -> None:
    """@relation(REV-099, scope=function)"""
    state, answer, job = desk.ask("POST", "repositories/a/b/full-reviews")
    assert state == "done" and "It has not started." in answer
    offer = next(one for one in desk.send("GET", "repositories")[1] if one["name"] == "a/b")["full_review"]  # type: ignore[index]
    assert (offer["id"], offer["state"]) == (job, "offered")
    desk.work()
    assert desk.job().state == "offered"
    assert desk.ask("POST", f"reviews/{job}/start")[1].endswith("is above max_dollars.")
    late = datetime.fromtimestamp(desk.now + 2 * DAY, UTC).isoformat()
    assert desk.ask("POST", f"reviews/{job}/start", max_dollars=9, start_at=late)[0] == "refused"
    assert desk.ask("POST", f"reviews/{job}/start", max_dollars=9, finish_by=late)[0] == "refused"
    soon = datetime.fromtimestamp(desk.now + 600, UTC).isoformat()
    assert desk.ask("POST", f"reviews/{job}/start", max_dollars=9, start_at=soon)[0] == "done"
    assert desk.ask("POST", "repositories/a/b/full-reviews")[0] == "refused"
    assert not desk.service.work()
    desk.now += 600
    desk.answers = [NOTHING] * 6
    desk.work()
    assert desk.job().state == "done"
    assert desk.spent() == 1.20
    assert ("whole", "token robot") in {(run.command, run.author) for run in desk.store.runs("a/b")}


def test_whole_repository_above_the_budget(desk: Desk) -> None:
    """@relation(REV-100, scope=function)"""
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=0.01))
    _, _, job = desk.ask("POST", "repositories/a/b/full-reviews")
    assert "left in the budget" in desk.ask("POST", f"reviews/{job}/start", max_dollars=9)[1]
    assert desk.job().state == "offered"


def test_budget_ends_between_two_parts(desk: Desk) -> None:
    """What is finished stays. @relation(REV-100, scope=function)"""
    _, _, job = desk.ask("POST", "repositories/a/b/full-reviews")
    assert desk.ask("POST", f"reviews/{job}/start", max_dollars=9)[0] == "done"
    desk.answers = [NOTHING] * 3
    assert desk.service.work()
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=0.0))
    desk.work()
    data = desk.store.review(job or 0)
    assert data and json.loads(data["data"])["parts"] == {"done": 1, "total": 2}


def test_budget_is_only_enough_for_one_part_in_batches(desk: Desk) -> None:
    """A part costs about 0.26 $ in batches, and 0.53 $ without them. @relation(REV-100, scope=function)"""
    _, _, job = desk.ask("POST", "repositories/a/b/full-reviews")
    until = datetime.fromtimestamp(desk.now + 7200, UTC).isoformat()
    assert desk.ask("POST", f"reviews/{job}/start", max_dollars=9, batch=True, finish_by=until)[0] == "done"
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=0.42))
    desk.work()
    assert (desk.job().state, len(desk.batches.sent)) == ("batch", 1)
    desk.now += 7000  # the time is short, but the full price does not fit
    desk.work()
    assert (desk.batches.states, desk.batches.direct) == (["in_progress"], [])
    desk.batches.answers = [answer(NOTHING)] * 3
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=0.0))
    for number in range(3):
        end_batches(desk, number)
    assert len(desk.batches.sent) == 3
    assert desk.data()["parts"] == {"done": 1, "total": 2}


@pytest.mark.parametrize("rights", [{"api": READ, "mcp": WRITE}, {"repositories": ("x/y",)}])
def test_rights_that_are_taken_away_after_the_order(desk: Desk, rights: dict[str, Any]) -> None:
    """@relation(REV-132, scope=function)"""
    _, _, whole_job = desk.ask("POST", "repositories/a/b/full-reviews")
    assert desk.ask("POST", f"reviews/{whole_job}/start", max_dollars=9)[0] == "done"
    desk.push(1, {"c.py": "c = 1\n"})
    _, _, job = desk.ask("POST", "repositories/a/b/pulls/1/reviews")
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, **rights))
    desk.work()
    for number in (whole_job, job):
        found = desk.store.job(number or 0)
        assert found and (found.state, found.reason) == ("refused", "the access token that asked for it may not do that any more")


@pytest.mark.parametrize("orders", [1, 2])
def test_refused_order_brings_the_automatic_review_back(desk: Desk, orders: int) -> None:
    """@relation(REV-100, scope=function)"""
    desk.push(1, {"c.py": "c = 1\n"})
    desk.service.poll()
    automatic = desk.store.jobs()[0].id
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=0.01))
    for deep in (False, True)[:orders]:
        assert desk.ask("POST", "repositories/a/b/pulls/1/reviews", deep=deep)[0] == "done"
    assert desk.store.job(automatic).state == "superseded"  # type: ignore[union-attr]
    desk.answers = list(FOUND)
    desk.now += 3600
    desk.work()
    assert desk.store.job(automatic).state == "done"  # type: ignore[union-attr]
    assert desk.spent() == 0
    # Now there is nothing to bring back.
    desk.ask("POST", "repositories/a/b/pulls/1/reviews")
    desk.work()
    assert desk.store.jobs()[0].state == "refused"
    assert desk.store.job(automatic).state == "done"  # type: ignore[union-attr]


def test_estimate_as_it_was_shown_is_enough(desk: Desk) -> None:
    """@relation(REV-099, scope=function)"""
    _, answer, job = desk.ask("POST", "repositories/a/b/full-reviews")
    shown = float(re.findall(r"cost ([0-9.]+) \$", answer)[0])
    desk.store._db.execute("UPDATE jobs SET estimate = ? WHERE id = ?", (shown + 0.004, job))
    assert desk.ask("POST", f"reviews/{job}/start", max_dollars=round(shown - 0.01, 2))[0] == "refused"
    assert desk.ask("POST", f"reviews/{job}/start", max_dollars=shown)[0] == "done"


def test_budget_must_be_enough_to_take_a_review_out_of_its_batch(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-100, scope=function)"""
    monkeypatch.setattr(api, "PATIENCE", 0)
    desk = Desk(tmp_path, OUTSIDE)
    desk.push(1, {"b.py": "a = 1\n"}, author=9)
    desk.round()
    job = desk.store.jobs()[0]
    assert job.state == "batch"
    price = job.estimate / BATCH_SHARE
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=price - 0.01))
    state, text, _ = desk.ask("POST", "repositories/a/b/pulls/1/reviews")
    assert state == "refused" and "left in the budget" in text
    assert desk.store.job(job.id) == job
    desk.tokens.change(desk.token, "robot", replace(desk.token.rights, budget=price + 0.01))
    assert desk.ask("POST", "repositories/a/b/pulls/1/reviews") == (
        "done", f"The review of commit {job.head[:12]} is ordered.", job.id)


def test_stop(desk: Desk) -> None:
    """@relation(REV-099, scope=function)"""
    _, _, job = desk.ask("POST", "repositories/a/b/full-reviews")
    assert desk.ask("POST", f"reviews/{job}/stop")[0] == "done"
    assert desk.job().state == "skipped"
    assert desk.ask("POST", f"reviews/{job}/stop")[0] == "refused"
    _, _, job = desk.ask("POST", "repositories/a/b/full-reviews")
    desk.ask("POST", f"reviews/{job}/start", max_dollars=9)
    assert desk.ask("POST", f"reviews/{job}/stop", at_once=True)[0] == "done"
    desk.work()
    assert desk.job().state == "skipped" and desk.spent() == 0


# Rights ----------------------------------------------------------------------


ALL = (("PUT", "repositories/a/b/pause", {}), ("DELETE", "repositories/a/b/pause", {}),
       ("PUT", "repositories/a/b/activation", {"write_on_github": True}), ("DELETE", "repositories/a/b/activation", {}),
       ("POST", "repositories/search", {}), ("POST", "repositories/a/b/pulls/1/reviews", {}),
       ("POST", "repositories/a/b/full-reviews", {}), ("POST", "reviews/1/start", {}), ("POST", "reviews/1/stop", {}))
COSTS = {0: False, 1: True, 2: True, 3: False, 4: False, 5: True, 6: False, 7: True, 8: False}


def test_rights(desk: Desk) -> None:
    """@relation(REV-099, REV-100, scope=function)"""
    desk.ask("POST", "repositories/a/b/full-reviews")  # job 1
    only_reads, no_budget = desk.new_token(5, READ, WRITE)[1], desk.new_token(0)[1]
    elsewhere, old = desk.new_token(5, repositories=("x/y",))[1], desk.new_token(5, days=0)[1]
    for place, (method, path, body) in enumerate(ALL):
        assert desk.send(method, path, only_reads, **body)[0] == 403, path
        assert desk.send(method, path, no_budget, **body)[0] == (403 if COSTS[place] else 202), path
        assert desk.send(method, path, elsewhere, **body)[0] == (202 if "search" in path else 404), path
        assert desk.send(method, path, old, **body)[0] == 401, path


def test_the_service_checks_everything_again(desk: Desk) -> None:
    """Whoever takes over the container of the API can write there whatever they want.

    @relation(REV-132, scope=function)
    """
    desk.ask("POST", "repositories/a/b/full-reviews")  # job 1
    tokens = (desk.new_token(5, READ, NONE)[0].id, desk.new_token(0, READ, WRITE)[0].id, desk.new_token(5, days=0)[0].id,
              desk.new_token(5, repositories=("x/y",))[0].id, "0" * 16, "../control/x")
    given = []
    for token in tokens:
        for name, number in ((actions.Name.RESUME, 0), (actions.Name.REVIEW, 1), (actions.Name.START, 1), (actions.Name.ACTIVATE, 0)):
            for way in (actions.API, "other"):
                given.append(Action(name, token, way, "a/b", number, max_dollars=99.0))
    desk.control.pause("a/b")
    for action in given:
        desk.given.give(action)
    desk.service.actions()
    states = {desk.store.action(action.id, action.token)["state"] for action in given}  # type: ignore[index]
    assert states == {"refused"}
    assert desk.control.paused_since("a/b") and desk.job().state == "offered"


def test_broken_files_are_no_actions(desk: Desk) -> None:
    """@relation(REV-132, scope=function)"""
    folder, good = desk.settings.actions, Action(actions.Name.PAUSE, desk.token.id, actions.API, "a/b")
    for number, text in enumerate(("", "[]", "{}", json.dumps(vars(good)), json.dumps(vars(good) | {"id": f"{4:032x}", "name": "rm"}),
                                   json.dumps(vars(good) | {"id": f"{5:032x}", "deep": "no"}),
                                   json.dumps(vars(good) | {"id": f"{6:032x}", "number": True}))):
        (folder / f"{number:032x}.json").write_text(text)
    (folder / "other.json").write_text("{}")
    desk.service.actions()
    assert [path.name for path in folder.iterdir()] == ["other.json"]
    assert desk.control.paused_since("a/b") is None


def test_an_action_is_never_carried_out_twice(desk: Desk) -> None:
    """@relation(REV-132, scope=function)"""
    action = Action(actions.Name.PAUSE, desk.token.id, actions.API, "a/b")
    desk.store.begin_action(action.id, action.token, action.way, desk.now)  # and then the service ended
    desk.given.give(action)
    desk.service.actions()
    assert desk.control.paused_since("a/b") is None
    found = desk.send("GET", f"actions/{action.id}")[1]
    assert found["state"] == "failed" and "interrupted" in found["answer"]
    assert desk.send("GET", f"actions/{action.id}", desk.new_token(5)[1])[0] == 404  # of another token


def test_errors(desk: Desk, monkeypatch: pytest.MonkeyPatch, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-132, scope=function)"""
    def fail(error: Exception) -> Any:
        def pull(*_: Any) -> Any:
            raise error
        return pull

    for error, state in ((PlatformError("secret text", 404), "refused"), (PlatformError("secret text", 502), "failed"),
                         (RuntimeError("secret text"), "failed")):
        monkeypatch.setattr(desk.github, "pull", fail(error))
        found = desk.ask("POST", "repositories/a/b/pulls/9/reviews")
        assert found[0] == state and "secret" not in found[1]
    assert caplog.text.count("secret text") >= 3
    monkeypatch.setattr(actions, "MAX_WAITING", 0)
    assert desk.send("PUT", "repositories/a/b/pause")[0] == 503
    monkeypatch.undo()
    desk.settings.actions.rename(desk.settings.actions.with_name("gone"))
    assert desk.send("PUT", "repositories/a/b/pause")[0] == 503


@pytest.mark.parametrize("body", [{"max_dollars": -1}, {"max_dollars": "nan"}, {"start_at": "2027-01-01T04:00:00"}, {"force": True}])
def test_bodies_that_are_refused(desk: Desk, body: dict[str, Any]) -> None:
    """@relation(REV-099, scope=function)"""
    desk.ask("POST", "repositories/a/b/full-reviews")
    assert desk.send("POST", "reviews/1/start", **body)[0] == 422


# MCP server, and the answer that waits for the service -------------------------


def test_tools_and_waiting_for_the_service(desk: Desk, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-099, REV-100, scope=function)"""
    monkeypatch.setattr(api, "PATIENCE", 20)
    monkeypatch.setattr(api, "LOOK", 0.02)
    secret = desk.new_token(0, NONE, WRITE)[1]
    end = threading.Event()

    def run() -> None:
        store = Store(desk.settings.data / "clawdigger.sqlite3")
        service = Service(desk.settings, desk.github, store, desk.provider, lambda: desk.now)  # type: ignore[arg-type]
        while not end.wait(0.02):
            service.actions()
        store.close()

    thread = threading.Thread(target=run)
    thread.start()
    try:
        with desk.client(secret) as client:
            def call(tool: str, **arguments: Any) -> tuple[bool, str]:
                answer = client.post("/mcp", json={"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
                    "name": tool, "arguments": arguments}}, headers={
                    "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-11-25"})
                result = answer.json()["result"]
                return bool(result.get("isError")), json.dumps(result)

            wrong, text = call("pause_repository", repository="a/b")
            assert not wrong and "The repository is paused." in text
            wrong, text = call("prepare_full_review", repository="a/b")
            assert not wrong and "will probably cost" in text
            job = desk.job().id
            assert call("resume_repository", repository="a/b")[0] and "no budget" in call("resume_repository", repository="a/b")[1]
            assert call("start_full_review", review_id=job, max_dollars=9)[0]
            assert call("review_pull_request", repository="a/b", pull_request=1)[0]
            assert not call("stop_full_review", review_id=job)[0]
            wrong, text = call("stop_full_review", review_id=job)
            assert wrong and "refused" in text
            assert call("get_action", action_id="x")[0]
            assert client.put("/api/v1/repositories/a/b/pause").status_code == 403
    finally:
        end.set()
        thread.join()
