"""Commands in comments."""

from __future__ import annotations

import json
from dataclasses import replace
from email.message import Message
from io import BytesIO
from pathlib import Path
from typing import Any
from urllib.error import HTTPError
from urllib.request import OpenerDirector

import pytest
from test_publish import BOT, GUIDE, Board, found
from test_review import decision, finding
from test_service import NONE, World

from clawdigger.commands import Command, parse
from clawdigger.control import Control
from clawdigger.github import GitHub, send
from clawdigger.platform import PlatformError, Spoken
from clawdigger.provider import ProviderError, Usage

COMMENT = "@digger review"


@pytest.mark.parametrize(("text", "expected"), [
    (COMMENT, Command("review")),
    ("Thanks!\r\n  @Digger  REVIEW Deep force.\r\n", Command("review", deep=True, force=True)),
    ("@digger[bot]: guide", Command("guide")),
    ("@digger resolve\n@digger review", Command("resolve")),
    ("@digger", Command("help")),
    ("@digger review everything please", Command("help")),
    ("@digger guide deep", Command("help")),
    ("Ask @digger review", None),
    ("> @digger review", None),
    ("```\n@digger review\n```", None),
    ("~~~~\n~~~\n@digger review\n~~~~\nx", None),
    ("~~~\n~~~example\n@digger review\n~~~", None),
    ("```\n``` py\n@digger review\n```", None),
    ("~~~\nx\n~~~ \t\n@digger review", Command("review")),
    ("```x```\n```\n@digger review\n```", None),
    ("```\nx\n```\n@digger review", Command("review")),
    ("@digger-two review", None),
    ("@diggers review", None),
    ("    @digger review", None),
])
def test_parse(text: str, expected: Command | None) -> None:
    """@relation(REV-009, scope=function)"""
    assert parse(text, "digger") == expected


class Talk(Board):
    """Also has comments of people."""

    def __init__(self, world: World) -> None:
        super().__init__(world)
        self.spoken: list[Spoken] = []
        self.world = world
        github: Any = world.github
        github.spoken = lambda _repository, since: [post for post in self.spoken if post.updated >= since]
        world.service.poll()  # from now on it listens

    def say(self, text: str, author: int = 1) -> None:
        number = 1000 + len(self.spoken)
        at = f"2027-01-{len(self.spoken) + 16:02}T00:00:00Z"
        self.spoken.append(Spoken(number, f"user{author}", text, 1, author, at, at))

    @property
    def answers(self) -> list[str]:
        return [post.text.partition(" -->\n")[2] for post in self.guides if "clawdigger:note:" in post.text]


@pytest.fixture
def world(tmp_path: Path) -> World:
    return World(tmp_path, "publish: [a/b]\n")


@pytest.fixture
def talk(world: World) -> Talk:
    return Talk(world)


def test_review_on_command_is_done_once(world: World, talk: Talk) -> None:
    """@relation(REV-001, REV-009, scope=function)"""
    found(world, finding())
    talk.say(COMMENT)
    world.answers = [{"findings": [finding(title="Second")]}, NONE, NONE, {"decisions": [decision(1, "keep")]}, GUIDE]
    world.round()
    assert world.states() == [(1, "done"), (1, "done")]
    review = world.store.review(2)
    assert review is not None
    assert [f["title"] for f in json.loads(review["data"])["findings"]] == ["Second", "T"]  # no second comment for T
    assert len(talk.placed) == 2
    assert talk.answers == [f"The review of commit {world.github.pulls[0].head[:12]} is ordered (job 2)."]
    world.round()
    world.store.set_comments_until("a/b", "2027-01-01T00:00:00Z")
    world.round()  # sees the comment again
    assert len(world.states()) == 2


def test_deep_review(world: World, talk: Talk) -> None:
    """@relation(REV-009, REV-016, REV-032, scope=function)"""
    found(world, finding())
    world.push(1, {"c.py": "c = 1\n"})
    talk.say("@digger review deep")
    look = {"number": 1, "state": "open", "reason": "x", "path": "b.py", "line": 1}
    world.answers = [NONE, NONE, NONE, {"earlier": [look]}, GUIDE]
    world.round()
    review = world.store.review(world.store.jobs()[0].id)
    assert review is not None
    assert (review["model"], review["lines"], json.loads(review["data"])["since"]) == ("claude-opus-5-6", 3, "")


def test_only_named_groups(tmp_path: Path) -> None:
    """@relation(REV-020, REV-032, scope=function)"""
    world = World(tmp_path, "publish: [a/b]\npeople: {commands: [maintainers, collaborators], block: [1]}\n")
    talk = Talk(world)
    world.push(1, {"b.py": "a = 1\n"}, author=9)
    for author in (1, 9):
        talk.say(COMMENT, author)
    talk.say("@digger review deep", 2)
    talk.spoken.append(replace(talk.spoken[0], id=7, author=BOT, author_id=2))
    world.round()
    assert talk.answers == ["You may not start a deep review here."]
    assert talk.seen == [1002]  # commands without an answer get no sign either
    assert world.states() == [(1, "skipped")]


def test_command_is_marked_before_it_is_carried_out(world: World, talk: Talk) -> None:
    """@relation(REV-043, scope=function)"""
    github: Any = world.github
    ask, seen_first = github.pull, []

    def pull(repository: str, number: int) -> Any:
        seen_first.append(list(talk.seen))
        return ask(repository, number)

    def refuse(_repository: str, _comment: int) -> None:
        raise PlatformError("no permission", 403)

    github.pull = pull
    world.push(1, {"b.py": "a = 1\n"}, author=9)
    talk.say("Thanks!")
    talk.say(COMMENT)
    world.service.poll()
    assert seen_first[0] == [1001]
    assert talk.answers == []  # the answer comes later
    github.mark_seen = refuse
    talk.say("@digger help")
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    assert len(talk.answers) == 2  # works without the permission, too


def test_old_comments_do_not_count(world: World) -> None:
    """@relation(REV-009, scope=function)"""
    talk = Talk(world)
    world.push(1, {"b.py": "a = 1\n"}, author=9)
    talk.spoken = [Spoken(1, "user1", COMMENT, 1, 1, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")]
    world.round()
    talk.spoken = [replace(talk.spoken[0], updated="2027-02-01T00:00:00Z")]  # only edited now
    world.round()
    talk.say("Thanks!")
    world.round()
    talk.spoken[-1] = replace(talk.spoken[-1], text=COMMENT, updated="2027-03-01T00:00:00Z")  # the newest one
    world.round()
    assert world.states() == [(1, "skipped")]


def test_guide_resolve_and_help(world: World, talk: Talk) -> None:
    """@relation(REV-009, REV-041, scope=function)"""
    world.push(1, {"b.py": "a = 1\nb = 2\n"}, author=9)
    talk.say("@digger guide")
    world.round()
    assert talk.answers == ["There is no review yet. Start one with `@digger review`."]
    talk.say(COMMENT)
    world.answers = [{"findings": [finding()]}, NONE, NONE, {"decisions": [decision(1, "keep")]}, GUIDE]
    world.round()
    talk.say("@digger guide")
    world.answers = [GUIDE | {"summary": "Again."}]
    world.round()
    assert any("Again." in post.text for post in talk.guides)
    talk.say("@digger resolve")
    talk.may_close = False
    world.round()
    assert "Contents: Read and write" in talk.answers[-1]
    talk.say("@digger resolve")
    talk.may_close = True
    world.round()
    assert talk.answers[-1] == "Closed conversations: 1."
    assert "Findings: 0 open, 1 done" in talk.done[0].text
    assert "closed by `digger[bot]`" in talk.done[0].text
    talk.say("@digger what can you do?")
    world.round()
    assert "- `@digger review deep`: " in talk.answers[-1]


def test_limits_are_told_and_force_overrides_them(tmp_path: Path) -> None:
    """@relation(REV-026, REV-027, scope=function)"""
    world = World(tmp_path, "publish: [a/b]\nlimits: {five_hours: 0.1}\n")
    talk = Talk(world)
    world.push(1, {"b.py": "a = 1\n"})
    world.round()
    assert world.states() == [(1, "refused")]
    (answer,) = talk.answers
    assert answer.startswith("No review: the estimate of 0.70 $ is above the whole limit of 0.10 $")
    assert answer.endswith("`@digger review force` starts it all the same.")
    talk.say("@digger review force")
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    assert world.states()[-1] == (1, "done")


def test_answer_stands_once_after_a_restart(world: World, talk: Talk, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-022, scope=function)"""
    def stopped(_note: int) -> None:
        raise KeyboardInterrupt

    talk.say("@digger help")
    world.service.poll()
    with monkeypatch.context() as patch, pytest.raises(KeyboardInterrupt):
        patch.setattr(world.store, "remove_note", stopped)  # the comment is written, but not yet noted
        world.service.work()
    world.round()
    assert len(talk.answers) == 1
    talk.say("@digger help")  # the same answer to another command does not count as written
    world.round()
    assert len(talk.answers) == 2


def test_answer_without_a_mark_is_always_written(world: World, talk: Talk) -> None:
    """@relation(REV-009, scope=function)"""
    for _ in range(2):  # from before the update, with the same text
        world.store._db.execute("INSERT INTO notes (repository, number, text, ready_at) VALUES ('a/b', 1, 'x', 0)")
        world.service.work()
    assert [post.text for post in talk.guides] == ["x", "x"]


def test_waiting_for_a_limit_is_told_once(tmp_path: Path) -> None:
    """@relation(REV-027, scope=function)"""
    world = World(tmp_path, "publish: [a/b]\nlimits: {five_hours: 1.3}\n")
    talk = Talk(world)
    found(world)  # costs 0.40 $ and the guide
    world.push(2, {"c.py": "\n".join(f"a{n} = 1" for n in range(900))})
    for _ in range(3):
        world.round()
    assert world.states()[-1] == (2, "waiting")
    (answer,) = talk.answers
    assert answer.startswith("The review waits about 5 h: ")


def test_next_push_does_not_repeat_the_limit(tmp_path: Path) -> None:
    """@relation(REV-027, REV-051, scope=function)"""
    world = World(tmp_path, "publish: [a/b]\nlimits: {five_hours: 1.3}\n")
    talk = Talk(world)
    found(world)  # costs 0.40 $ and the guide
    long = "\n".join(f"a{n} = 1" for n in range(900))
    for name in ("c.py", "c.py"):
        world.push(2, {name: long})
        long += "\n"
        world.round()
    assert world.states()[-2:] == [(2, "superseded"), (2, "waiting")]
    assert len(talk.answers) == 1
    world.service.request("a/b", 2, force=False)  # who asks gets an answer
    world.round()
    assert len(talk.answers) == 2
    world.service.request("a/b", 2, force=True)
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    assert world.states()[-1] == (2, "done")
    assert len(talk.answers) == 2
    world.push(2, {"f.py": long})  # after a review it is news again
    world.round()
    assert world.states()[-1] == (2, "waiting")
    assert len(talk.answers) == 3


def test_limit_that_could_not_be_written_is_told_again(tmp_path: Path) -> None:
    """@relation(REV-051, scope=function)"""
    world = World(tmp_path, "publish: [a/b]\nlimits: {five_hours: 0.1}\n")
    talk = Talk(world)
    github: Any = world.github
    write = github.write_comment

    def failing(*_: Any) -> None:
        raise PlatformError("down", 502)

    github.write_comment = failing
    world.push(1, {"b.py": "a = 1\n"})
    for _ in range(6):
        world.round(minutes=400)
    github.write_comment = write
    world.round(minutes=400)
    assert talk.answers == []  # given up
    world.push(1, {"b.py": "a = 2\n"})
    world.round()
    assert len(talk.answers) == 1


def test_answer_is_written_later_and_errors_are_named(world: World, talk: Talk) -> None:
    """@relation(REV-009, scope=function)"""
    write = talk.write_comment
    github: Any = world.github
    errors = [PlatformError("down", 502)]

    def failing(*given: Any) -> None:
        if errors:
            raise errors.pop()
        write(*given)

    github.write_comment = failing
    talk.say("@digger help")
    world.round()
    assert talk.answers == []
    world.round()
    assert len(talk.answers) == 1
    ask, states = github.pull, [404, 429, 502]

    def pull(repository: str, number: int) -> Any:
        if states:
            raise PlatformError("no", states.pop())
        return ask(repository, number)

    github.pull = pull
    talk.say(COMMENT)
    world.round()  # 502 and 429: tries again
    world.round()
    assert len(talk.answers) == 1
    world.round()
    assert talk.answers[-1] == "GitHub refused: 404"


def test_comments_of_issues_only_move_the_time(world: World, talk: Talk) -> None:
    """@relation(REV-009, scope=function)"""
    talk.say(COMMENT)
    talk.spoken[0] = replace(talk.spoken[0], number=0)
    world.round()
    assert (talk.answers, world.states()) == ([], [])
    assert world.store.comments_until("a/b") == talk.spoken[0].updated


def test_no_answer_after_writing_was_switched_off(world: World, talk: Talk) -> None:
    """@relation(REV-009, scope=function)"""
    world.store.add_note("c/d", 1, "x", world.now)
    world.round()
    assert talk.answers == []
    assert world.store.next_note(world.now) is None


@pytest.mark.parametrize(("headers", "text", "status"), [
    ({}, "Resource not accessible by integration", 403),
    ({"Retry-After": "60"}, "", 429),
    ({"X-RateLimit-Remaining": "0"}, "", 429),
    ({}, "You have exceeded a secondary rate limit", 429),
])
def test_too_many_requests(monkeypatch: pytest.MonkeyPatch, headers: dict[str, str], text: str, status: int) -> None:
    given = Message()
    for name, value in headers.items():
        given[name] = value

    def refuse(*_args: Any, **_more: Any) -> None:
        raise HTTPError("https://x/y", 403, "Forbidden", given, BytesIO(json.dumps({"message": text}).encode()))

    monkeypatch.setattr(OpenerDirector, "open", refuse)
    with pytest.raises(PlatformError) as caught:
        send("GET", "https://x/y", {}, None)
    assert caught.value.status == status


def test_github_marks_comments_of_issues() -> None:
    """@relation(REV-009, scope=function)"""
    def send(_method: str, address: str, _headers: Any, _body: Any) -> Any:
        if "/issues/comments" in address:
            assert "since=2027-01-01T00%3A00%3A00Z&" in address
            more = {"user": {"login": "x", "id": 5}, "body": "b", "created_at": "c", "updated_at": "u"}
            return [{"id": 1, "html_url": "https://github.com/a/b/pull/3#issuecomment-1"} | more,
                    {"id": 2, "html_url": "https://github.com/a/b/issues/4#issuecomment-2"} | more]
        return {"id": 1, "token": "x", "expires_at": "2099-01-01T00:00:00Z"}

    github = GitHub("https://github.com", 7, "", send)
    github._proof = lambda: "proof"  # type: ignore[method-assign]
    assert github.spoken("a/b", "2027-01-01T00:00:00Z") == [
        Spoken(1, "x", "b", 3, 5, "c", "u"), Spoken(2, "x", "b", 0, 5, "c", "u")]


# Pauses and who caused what ----------------------------------------------------


@pytest.fixture
def control(world: World) -> Control:
    world.settings.control.mkdir()
    return Control(world.settings.control)


def test_paused_repository(world: World, talk: Talk, control: Control) -> None:
    """@relation(REV-049, REV-119, scope=function)"""
    control.pause("a/b")
    world.push(1, {"b.py": "a = 1\n"})
    world.push(2, {"c.py": "a = 1\n"}, author=9)  # not reviewed anyway, so nobody needs to know
    world.round()
    world.push(1, {"b.py": "a = 2\n"})
    world.round()
    assert world.states() == [(1, "skipped"), (2, "skipped"), (1, "skipped")]
    assert talk.answers == [("ClawDigger is paused for this repository. When the pause ends, it looks at "
                            "this pull request by itself.")]
    talk.say(COMMENT)
    talk.say(COMMENT, author=9)
    world.round()
    assert len(world.states()) == 3
    (_, answer) = talk.answers
    assert "has not carried out the command" in answer
    assert world.store.runs("a/b") == []
    control.end_pause("a/b")
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    assert world.states() == [(1, "skipped"), (2, "skipped"), (1, "done")]


def test_pause_while_reviews_wait(world: World, talk: Talk, control: Control) -> None:
    """@relation(REV-049, REV-119, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [NONE, ProviderError("down", Usage())]
    world.round()  # has begun
    world.push(2, {"c.py": "a = 1\n"})
    world.service.poll()
    control.pause("a/b")
    world.push(1, {"b.py": "a = 2\n"})  # must not replace the one that has begun
    world.answers = [NONE, NONE, GUIDE]
    world.round()
    assert world.states() == [(1, "done"), (2, "skipped"), (1, "skipped")]
    assert len(talk.answers) == 2


def test_review_on_command_is_not_made_up_for(world: World, talk: Talk, control: Control) -> None:
    """@relation(REV-049, REV-119, scope=function)"""
    world.push(1, {"b.py": "a = 1\n"})
    world.service.request("a/b", 1, force=False)
    control.pause("a/b")
    world.round()
    world.round()
    (answer,) = talk.answers
    assert "Write it again when the pause ends" in answer
    control.end_pause("a/b")
    world.round()
    assert world.states() == [(1, "skipped")]


def test_who_caused_what(world: World, talk: Talk) -> None:
    """@relation(REV-048, scope=function)"""
    found(world, finding())  # by itself
    talk.say("@digger review deep")
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    talk.say("@digger guide", author=1)
    world.answers = [GUIDE]
    world.round()
    talk.say("@digger help")
    world.round()
    runs = {(run.command, run.author, run.model): run.dollars for run in world.store.runs("a/b")}
    assert set(runs) == {
        ("", "", "claude-sonnet-5-6"), ("", "", "claude-haiku-5-5"),
        ("review deep", "user1", "claude-opus-5-6"), ("review deep", "user1", "claude-haiku-5-5"),
        ("guide", "user1", "claude-haiku-5-5"), ("help", "user1", None)}
    assert sum(runs.values()) == pytest.approx(sum(dollars for _, dollars in world.store.spent()))
