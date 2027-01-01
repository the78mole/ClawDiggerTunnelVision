"""Writing the guide and the review into a pull request."""

from __future__ import annotations

import json
import re
from dataclasses import replace
from pathlib import Path
from typing import Any

import pytest
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from test_review import commit, decision, finding, git
from test_service import NONE, World

from clawdigger import publish
from clawdigger.github import GitHub
from clawdigger.platform import Conversation, Placed, PlatformError, Post, Remark
from clawdigger.provider import AnthropicProvider, ProviderError, Usage
from clawdigger.texts import Texts

BOT = "digger[bot]"
GUIDE = {"summary": "It adds `b.py`.", "parts": [{"title": "New file", "text": "Look here.", "files": ["b.py", "no.py"]}]}


class Board:
    """The writing part of the platform."""

    def __init__(self, world: World) -> None:
        self.guides: list[Post] = []
        self.done: list[Post] = []
        self.remarks: list[Remark] = []
        self.commits: list[str | None] = []
        self.visible = {"b.py": {1}}
        self.fail: list[PlatformError] = []
        self.fail_files: list[PlatformError] = []
        self.unknown = False  # whether the commit is gone
        github: Any = world.github
        for name in ("own_name", "comments", "reviews", "visible_lines", "write_comment", "write_review",
                     "write_file_remark", "rewrite_remark", "rewrite_review", "conversations", "close_conversation", "mark_seen",
                     "show_check"):
            setattr(github, name, getattr(self, name))
        github.remarks = lambda _repository, _number: self.placed
        self.placed: list[Placed] = []
        self.closed: dict[int, str] = {}
        self.answered: set[int] = set()
        self.may_close = True
        self.seen: list[int] = []

    def own_name(self) -> str:
        return BOT

    def comments(self, _repository: str, _number: int) -> list[Post]:
        return self.guides

    def reviews(self, _repository: str, _number: int) -> list[Post]:
        return self.done

    def visible_lines(self, _repository: str, _base: str, _head: str) -> dict[str, set[int]]:
        if self.unknown:
            raise PlatformError("Not Found", 404)
        return self.visible

    def write_comment(self, _repository: str, _number: int, text: str, replaces: int | None) -> None:
        self.guides = [post for post in self.guides if post.id != replaces]
        self.guides.append(Post(replaces or 100 + len(self.guides), BOT, text))

    def mark_seen(self, _repository: str, comment: int) -> None:
        self.seen.append(comment)

    def show_check(self, *_given: Any) -> int:
        return 1

    def write_file_remark(self, _repository: str, _number: int, _commit: str, remark: Remark) -> None:
        if self.fail_files:
            raise self.fail_files.pop(0)
        self.placed.append(Placed(50 + len(self.placed), BOT, remark.text, remark.path, 0))

    def rewrite_remark(self, _repository: str, remark: int, text: str) -> None:
        self.placed = [replace(post, text=text) if post.id == remark else post for post in self.placed]

    def rewrite_review(self, _repository: str, _number: int, review: int, text: str) -> None:
        self.done = [replace(post, text=text) if post.id == review else post for post in self.done]

    def conversations(self, _repository: str, _number: int) -> dict[int, Conversation]:
        return {post.id: Conversation(f"T{post.id}", post.id in self.closed, self.closed.get(post.id, ""),
                                      post.id in self.answered)
                for post in self.placed}

    def close_conversation(self, _repository: str, conversation: str) -> None:
        if not self.may_close:
            raise PlatformError("no permission", 403)
        self.closed[int(conversation[1:])] = BOT

    def write_review(self, _repository: str, _number: int, commit: str | None, text: str, remarks: list[Remark]) -> None:
        if self.fail:
            raise self.fail.pop(0)
        self.commits.append(commit)
        self.remarks += remarks
        self.placed += [Placed(len(self.placed) + n, BOT, remark.text, remark.path, remark.line)
                        for n, remark in enumerate(remarks)]
        self.done.append(Post(len(self.done), BOT, text))


@pytest.fixture
def world(tmp_path: Path) -> World:
    return World(tmp_path, "publish: [a/b]\n")


@pytest.fixture
def board(world: World) -> Board:
    return Board(world)


def found(world: World, *findings: dict[str, Any], guide: Any = GUIDE) -> str:
    """One review with these findings."""
    head = world.push(1, {"b.py": "a = 1\nb = 2\n"})
    decisions = {"decisions": [decision(number, "keep") for number in range(1, len(findings) + 1)]}
    world.answers = [{"findings": list(findings)}, NONE, NONE, *([decisions] if findings else []), guide]
    world.round()
    return head


def test_guide_and_remarks(world: World, board: Board) -> None:
    """@relation(REV-006, REV-007, REV-014, scope=function)"""
    head = found(world, finding(), finding(line=2, title="Second"))
    (guide,), (review,) = board.guides, board.done
    assert guide.text.startswith(publish.GUIDE_MARK)
    assert "It adds `b.py`." in guide.text
    assert "1. **New file:** Look here.<br>`b.py`\n" in guide.text  # not the file that is not in the change
    assert "Blocking findings: 2" in guide.text
    assert "only a hint, not an approval" in guide.text
    assert re.search(r"2 reviewed lines, 0\.81 \$, 500,000 input tokens", guide.text)  # 4 x 0.20 and the guide
    assert board.commits == [head]
    ((path, line, text),) = [(remark.path, remark.line, remark.text) for remark in board.remarks]
    assert (path, line) == ("b.py", 1)
    assert text.startswith("<!-- clawdigger:finding:1-0 -->\n<details open><summary><img src=")
    assert "<b>T</b></summary>\n\nText\n" in text
    assert "### 🔴 Changes recommended" in review.text
    assert "<b>Open findings: 2</b>" in review.text
    (on_line,) = [post for post in board.placed if post.line]
    assert f"[T](https://github.com/a/b/pull/1#discussion_r{on_line.id}) · new" in review.text
    assert "Without a comment" not in review.text
    assert world.models[-1] == "claude-haiku-5-5"
    assert (world.store.post(1) or {})["state"] == "done"


def test_clean_code_remark_names_its_principle(world: World, board: Board) -> None:
    """@relation(REV-101, scope=function)"""
    remark = finding(kind="clean_code", rule="CC-RED-01", severity="none", title="Twice")
    found(world, remark, finding(line=2))
    page = "https://github.com/the78mole/ClawDiggerTunnelVision/blob/main/docs/clean-code"
    texts = [post.text for post in board.placed]
    assert [f'> <b><a href="{page}.md#dry">DRY</a>:</b> <b>Twice</b></summary>' in text for text in texts].count(True) == 1
    assert [page in text for text in texts].count(True) == 1  # not at the defect
    assert f"> [DRY]({page}.md#dry): [Twice](https://github.com/a/b/pull/1#discussion_r" in board.done[0].text
    german = publish._folded(remark | {"search": 3}, Texts("German"))
    assert f"{page}_de.md#dry" in german


def test_line_that_github_does_not_show(world: World, board: Board) -> None:
    """GitHub would refuse the review with a remark there. @relation(REV-046, scope=function)"""
    head = found(world, finding(), finding(line=2, title="Second"))
    (remark,) = [post for post in board.placed if not post.line]
    assert remark.path == "b.py"
    assert remark.text.startswith("<!-- clawdigger:finding:1-1 -->\n"
                                  f"[line 2](https://github.com/a/b/blob/{head}/b.py#L2), not in the part")
    assert "<b>Second</b>" in remark.text
    assert f"[Second](https://github.com/a/b/pull/1#discussion_r{remark.id}) · new" in board.done[0].text
    later(world, 1, "open", "fixed")
    assert board.closed == {remark.id: BOT}
    fixed = next(post for post in board.placed if post.id == remark.id).text
    assert fixed.startswith(publish.FIXED_MARK)
    assert f"{publish.CLOSED_MARK}\n[line 2](https://github.com/a/b/blob/{head}/b.py#L2), not in the part" in fixed


def test_comments_on_files_stand_once_after_an_interruption(world: World, board: Board) -> None:
    """@relation(REV-046, scope=function)"""
    board.fail = [PlatformError("no answer")]
    found(world, finding(line=2))
    assert (len(board.placed), len(board.done)) == (1, 0)
    world.now += 301
    world.round()
    assert (len(board.placed), len(board.done)) == (1, 1)


def test_comment_on_a_file_stands_alone_if_a_push_shows_its_line(world: World, board: Board) -> None:
    """@relation(REV-046, scope=function)"""
    board.fail = [PlatformError("no answer")]
    found(world, finding(line=2))
    board.visible = {"b.py": {1, 2}}
    later(world, 1, "open")
    assert (len(board.placed), len(board.done), len(board.remarks)) == (1, 1, 0)


@pytest.mark.parametrize("changed", [True, False])
def test_finding_without_a_comment(world: World, board: Board, changed: bool) -> None:
    """GitHub refuses the comment, or the file is not in the change. @relation(REV-046, scope=function)"""
    if changed:
        board.fail_files = [PlatformError("refused", 422)]
    else:
        board.visible = {}
    found(world, finding(line=2, title="Second"), *([finding()] if changed else []))
    alone = board.done[0].text.partition("#### Without a comment of its own")[2]
    assert "`b.py`, line 2\n\n<details open>" in alone
    assert "<b>Second</b>" in alone
    assert len(board.placed) == changed  # the comment on a line stands all the same


def test_no_findings_no_review_and_the_next_review_replaces_the_guide(world: World, board: Board) -> None:
    """@relation(REV-006, REV-007, scope=function)"""
    board.guides = [Post(1, "someone", publish.GUIDE_MARK), Post(2, BOT, "other")]
    found(world)
    world.answers = [NONE] * 3 + [GUIDE | {"summary": "Again."}]
    world.service.request("a/b", 1, force=False)
    world.round()
    assert [post.author for post in board.guides] == ["someone", BOT, BOT]
    assert "Again." in board.guides[-1].text
    assert "No blocking finding" in board.guides[-1].text
    assert board.done == []


def test_after_an_interruption_nothing_stands_twice(world: World, board: Board) -> None:
    """@relation(REV-006, REV-007, scope=function)"""
    board.fail = [PlatformError("no answer")]
    found(world, finding())
    post = world.store.post(1)
    assert post is not None
    assert (post["state"], post["attempts"], len(board.guides), len(board.done)) == ("waiting", 1, 1, 0)
    world.now += 301
    world.round()  # needs no further answer of the model
    assert (len(board.guides), len(board.done)) == (1, 1)
    world.service.publish(1)
    world.round()
    assert (len(board.guides), len(board.done)) == (1, 1)


def later(world: World, number: int, *states: str, new: tuple[dict[str, Any], ...] = ()) -> None:
    """A push and its review. ``states`` are those of the findings that stand."""
    world.push(1, {"b.py": "a = 1\nb = 2\n" + "c = 3\n" * number})
    looks = [{"number": n, "state": state, "reason": "See `b.py`, @user", "path": "b.py", "line": 1}
             for n, state in enumerate(states, 1)]
    check = {"decisions": [decision(n, "keep") for n in range(1, len(new) + 1)], "earlier": looks}
    world.answers = [{"findings": list(new)}, *([check] if new or looks else []), GUIDE]
    world.round()
    assert world.answers == []


def test_fixed_findings_are_marked(world: World, board: Board) -> None:
    """@relation(REV-005, scope=function)"""
    found(world, finding(), finding(title="Second"))
    board.placed.append(replace(board.placed[0], id=9, author="someone"))
    later(world, 1, "fixed", "open", new=(finding(title="Third"),))
    first, second, foreign, third = board.placed
    assert first.text.startswith(f"{publish.FIXED_MARK}\n<!-- clawdigger:finding:1-0 -->\n{publish.CLOSED_MARK}\n<details><summary>✓ ")  # folded
    assert "Fixed with commit" in first.text
    assert "@user" not in first.text
    assert board.closed == {first.id: BOT}
    assert ["-->\n<details open>" in post.text for post in (second, foreign, third)] == [True] * 3
    old, new = board.done
    assert old.text == (f"{publish.review_mark(1)}\n[The list of findings is in the newest review.]"
                        f"(https://github.com/a/b/pull/1#pullrequestreview-{new.id})")
    assert "Findings: 2 open (1 new), 1 done" in new.text
    assert "· still open" in new.text
    assert re.search(r"\[T\]\(\S+#discussion_r0\) · Fixed with commit \w+: See `b.py`", new.text)
    assert "Only the part since commit" in new.text
    assert "Blocking findings: 2" in board.guides[0].text
    later(world, 2, "fixed", "open")
    assert (len(board.done), len(board.guides), len(board.placed)) == (2, 1, 4)  # nothing new, so no further review
    assert "Findings: 1 open, 2 done" in board.done[-1].text  # but the state of now
    assert board.done[-1].text.startswith(publish.review_mark(2))
    later(world, 3, "fixed")
    assert "### 🟢 No open findings" in board.done[-1].text
    assert "<b>Done: 3</b>" in board.done[-1].text


def test_conversations_closed_by_hand_and_without_the_right(world: World, board: Board) -> None:
    """@relation(REV-041, REV-042, REV-118, scope=function)"""
    found(world, finding(), finding(title="Second"))
    board.closed[board.placed[0].id] = "someone"
    board.may_close = False
    later(world, 1, "open", "fixed")
    text = board.done[0].text
    assert "Findings: 0 open, 2 done" in text
    assert "· closed by `someone`" in text
    assert "No blocking finding" in board.guides[0].text
    assert "-->\n<details open>" in board.placed[0].text  # folded by GitHub
    assert board.placed[1].text.startswith(publish.FIXED_MARK)
    assert list(board.closed) == [board.placed[0].id]
    board.may_close = True  # the right came later
    later(world, 2, "open")
    assert set(board.closed) == {post.id for post in board.placed}
    assert publish.CLOSED_MARK in board.placed[1].text
    del board.closed[board.placed[1].id]  # a person opens it again
    later(world, 3, "open")
    assert list(board.closed) == [board.placed[0].id]


def test_list_follows_the_conversations(world: World, board: Board) -> None:
    """@relation(REV-054, scope=function)"""
    found(world, finding(), finding(title="Second"))
    models, written = len(world.models), []
    github: Any = world.github
    github.show_check = lambda *given: written.append(given[-1].summary) or 1

    def look() -> str:
        for _ in range(2):
            world.service.poll()
            while world.service.work():
                pass
        return board.done[0].text

    assert "Findings: 2 open (2 new), 0 done" in look()
    for post in board.placed:
        board.closed[post.id] = "someone"
    text = look()
    assert "### 🟢 No open findings" in text
    assert "Findings: 0 open, 2 done" in text
    assert "No blocking finding" in board.guides[0].text
    assert written[-1].startswith("Open findings: 0")
    del board.closed[board.placed[0].id]
    assert "Findings: 1 open (1 new), 1 done" in look()
    talks = board.conversations
    github.conversations = lambda *given: talks(*given) | {900: Conversation("T900", True, "someone")}
    github.write_comment = None  # the conversation of others changes nothing, so nothing is written
    look()
    assert (len(board.done), len(world.models)) == (1, models)
    job = world.store.latest_job("a/b", 1)
    post = job and world.store.post(job.id)
    assert post is not None and post["attempts"] == 0


def test_push_waits_less_once_all_findings_are_answered(world: World, board: Board) -> None:
    """@relation(REV-071, scope=function)"""
    found(world, finding(), finding(title="Second"))
    first, second = (post.id for post in board.placed)

    def wait() -> float:
        world.service.poll()
        while world.service.work():  # writes the list again after a conversation was closed
            pass
        job = world.store.latest_job("a/b", 1)
        assert job is not None and job.state == "waiting"
        return job.ready_at - world.now

    world.push(1, {"c.py": "c = 1\n"})
    assert wait() == 300
    board.answered.add(first)
    world.now += 60
    assert wait() == 240  # one finding still has no answer
    board.closed[second] = "someone"
    assert wait() == 60
    world.now += 30
    assert wait() == 30  # another look does not start the time again
    world.push(1, {"c.py": "c = 2\n"})
    assert wait() == 60
    job = world.store.latest_job("a/b", 1)
    assert job is not None
    world.store.postpone(job, world.now + 1800, "a limit")
    assert wait() == 1800


def test_answers_are_looked_for_every_minute_despite_webhooks(world: World, board: Board) -> None:
    """@relation(REV-071, scope=function)"""
    found(world, finding())
    world.service.poll()
    while world.service.work():
        pass
    world.push(1, {"c.py": "c = 1\n"})
    world.service._woken_at["a/b"] = world.now
    world.service.poll()
    board.answered.add(board.placed[0].id)
    world.now += 60
    world.service.poll()
    job = world.store.latest_job("a/b", 1)
    assert job is not None and job.ready_at == world.now + 60


def test_deleted_comments_do_not_hold_up_the_shorter_wait(world: World, board: Board) -> None:
    """@relation(REV-071, scope=function)"""
    found(world, finding(), finding(title="Second"))
    world.push(1, {"c.py": "c = 1\n"})
    talks = board.conversations("a/b", 1)
    github: Any = world.github
    for left, wait in (({}, 300), (dict([*talks.items()][:1]), 300)):
        github.conversations = lambda *_given, left=left: left
        world.service.poll()
        job = world.store.latest_job("a/b", 1)
        assert job is not None and job.ready_at == world.now + wait
    board.answered.add(board.placed[0].id)
    github.conversations = lambda *given: dict([*board.conversations(*given).items()][:1])
    world.service.poll()
    job = world.store.latest_job("a/b", 1)
    assert job is not None and job.ready_at == world.now + 60


def test_answers_are_looked_for_again_after_the_list_was_written(world: World, board: Board) -> None:
    """@relation(REV-071, scope=function)"""
    found(world, finding())
    world.push(1, {"c.py": "c = 1\n"})
    review = world.store.last_review("a/b", 1)
    assert review is not None
    world.store.renew_post(review, world.now + 30)
    world.service._woken_at["a/b"] = world.now
    world.service.poll()
    assert "a/b" not in world.service._look_at  # otherwise the next look comes after ten minutes


def test_change_of_a_conversation_during_the_next_review(world: World, board: Board) -> None:
    """The first review still counts as written when the second one replaces it.

    @relation(REV-054, scope=function)
    """
    found(world, finding(), finding(title="Second"))
    keep = world.store.keep_review

    def meanwhile(*given: Any) -> None:
        board.closed[board.placed[0].id] = "someone"
        world.service.poll()
        keep(*given)

    world.store.keep_review = meanwhile  # type: ignore[method-assign]
    later(world, 1, "open", "open")
    first = world.store.post(1)
    assert first is not None and first["state"] == "superseded"
    assert len(board.done) == 1
    assert "Findings: 1 open, 1 done" in board.done[0].text


def test_list_without_a_guide_asks_no_model(world: World, board: Board) -> None:
    """@relation(REV-054, scope=function)"""
    found(world, finding(), guide=ProviderError("down", Usage()))
    models = len(world.models)
    board.closed[board.placed[0].id] = "someone"
    world.service.poll()
    while world.service.work():
        pass
    assert "Findings: 0 open, 1 done" in board.done[0].text
    assert len(world.models) == models


def test_conversation_is_closed_later_if_they_were_unknown(world: World, board: Board) -> None:
    """@relation(REV-041, scope=function)"""
    found(world, finding())
    github: Any = world.github

    def unknown(*_given: Any) -> None:
        raise PlatformError("no answer")

    github.conversations = unknown
    later(world, 1, "fixed")
    assert (board.placed[0].text.startswith(publish.FIXED_MARK), board.closed) == (True, {})
    github.conversations = board.conversations
    later(world, 2)
    assert board.closed == {board.placed[0].id: BOT}


def test_fixed_finding_without_a_comment_keeps_its_text(world: World, board: Board) -> None:
    """@relation(REV-042, scope=function)"""
    board.visible = {}
    found(world, finding(text="A long explanation"))
    later(world, 1, "fixed")
    text = board.done[0].text
    assert "Findings: 0 open, 1 done" in text
    assert "<details><summary>✓ " in text.partition("Without a comment of its own")[2]
    assert "A long explanation" in text


def test_the_right_one_of_two_equal_findings_is_marked_once() -> None:
    """@relation(REV-007, scope=function)"""
    old = finding() | {"search": 1, "origin": {"job": 1, "path": "b.py", "line": 7}}
    data = {"head": "2" * 40, "fixed": [{"finding": old, "reason": "gone"}]}
    data["findings"] = []
    placed = [Placed(1, BOT, "**high: T**\n\nText", "b.py", 1), Placed(2, BOT, "**high: T**\n\nText", "b.py", 7)]
    (entry,) = publish.entries(data, 2, [], placed, {}, 1)
    text = publish.remark(entry, Texts("German"))
    assert (entry.remark, "Behoben mit Commit 222222222222" in text) == (placed[1], True)
    placed[1] = replace(placed[1], text=text)
    assert publish.entries(data, 2, [], placed, {}, 1)[0].remark == placed[1]
    assert publish.entries(data | {"fixed": []}, 2, [], placed[:1], {}, 1) == []
    assert publish.entries(data, 2, [], placed[:1], {}, 1)[0].remark is None  # that one is another finding
    marked = [replace(post, line=7, text=f"<!-- clawdigger:finding:1-{number} -->\n{post.text}")
              for number, post in enumerate(placed)]
    for number, expected in ((1, marked[1]), (2, None)):  # the last one had no comment on a line
        old["origin"] |= {"number": number}
        assert publish.entries(data, 2, [], marked, {}, 1)[0].remark == expected


def test_note_that_could_not_be_written_comes_with_the_next_review(world: World, board: Board) -> None:
    """@relation(REV-005, scope=function)"""
    found(world, finding())
    github: Any = world.github
    write, errors = board.rewrite_remark, [PlatformError("no answer")]

    def failing(*given: Any) -> None:
        if errors:
            raise errors.pop()
        write(*given)

    github.rewrite_remark = failing
    later(world, 1, "fixed", new=(finding(title="New"),))
    fixed_by = world.github.pulls[0].head[:12]
    assert not board.placed[0].text.startswith(publish.FIXED_MARK)
    later(world, 2, "open")  # knows nothing of the fixed one
    assert f"Fixed with commit {fixed_by}" in board.placed[0].text
    assert list(board.closed) == [board.placed[0].id]


def test_findings_that_were_never_written_come_with_the_next_review(world: World, board: Board) -> None:
    """@relation(REV-007, scope=function)"""
    board.fail = [PlatformError("no right", 403)]
    found(world, finding())
    later(world, 1, "open")  # replaces the review that could not be written
    assert ["<b>T</b>" in remark.text for remark in board.remarks] == [True]
    later(world, 2, "open")
    assert len(board.remarks) == 1
    later(world, 3, "fixed")
    assert board.placed[0].text.startswith(publish.FIXED_MARK)


@pytest.mark.parametrize("unknown", [True, False])
def test_removed_commit(world: World, board: Board, unknown: bool) -> None:
    """@relation(REV-007, scope=function)"""
    board.unknown = unknown
    board.fail = [] if unknown else [PlatformError("commit is not part of the pull request", 422)]
    found(world, finding())
    assert (board.commits, board.remarks) == ([None], [])
    assert "<b>T</b>" in board.done[0].text


def test_gives_up_and_keeps_the_review(world: World, board: Board) -> None:
    """@relation(REV-007, scope=function)"""
    board.fail = [PlatformError("no right", 403)] * 9
    found(world, finding())
    for _ in range(6):
        world.now += 30_000
        world.round()
    post = world.store.post(1)
    assert post is not None
    assert (post["state"], post["reason"], world.states()) == ("failed", "no right", [(1, "done")])


def test_guide_without_an_answer_of_the_model(world: World, board: Board) -> None:
    """@relation(REV-006, scope=function)"""
    board.fail = [PlatformError("no answer")]
    found(world, finding(), guide=ProviderError("refused", Usage()))
    world.now += 301
    world.round()  # does not ask the model again, for which there is no answer
    assert "There is no description" in board.guides[0].text
    assert len(board.done) == 1
    world.answers = [GUIDE]
    world.service.publish(1)  # a person wants another attempt
    world.round()
    assert "It adds" in board.guides[0].text


def test_only_named_repositories(tmp_path: Path) -> None:
    """@relation(REV-006, REV-007, scope=function)"""
    world = World(tmp_path)
    board = Board(world)
    found(world, finding())
    assert (board.guides, board.done, len(world.answers)) == ([], [], 1)
    with pytest.raises(ValueError, match="setting publish"):
        world.service.publish(1)
    world.store.add_post(1, world.now)  # was switched off while it waited
    world.round()
    assert board.guides == []


def test_earlier_review_can_be_written_later(world: World, board: Board) -> None:
    """@relation(REV-006, REV-007, scope=function)"""
    head = world.push(1, {"b.py": "a = 1\n"})
    base = git(world.origin, "rev-parse", "main")
    job = world.store.add_job("a/b", 1, head, base, "T", "", now=1, ready_at=1, state="done")
    assert job
    kept = world.store.job(job)
    assert kept
    old = {"base": base, "head": head, "model": "m", "reviewed_lines": 1, "reports": [], "dropped": [], "cost": 1.1,
           "findings": [finding() | {"search": 1}], "usage": vars(Usage()), "verdict": "open"}
    world.store.keep_review(kept, "m", 1, 1.1, old, "", 1)
    world.answers = [GUIDE]
    world.service.publish(job)
    world.round()
    assert (len(board.guides), len(board.remarks)) == (1, 1)
    with pytest.raises(ValueError, match="has no review"):
        world.service.publish(9)


def test_language_and_fixed_findings(world: World, board: Board) -> None:
    """@relation(REV-006, REV-007, scope=function)"""
    commit(world.origin, {".clawdigger.yml": "language: German\n", "x.sdoc": "[DOCUMENT]\nTITLE: X\n"})
    world.push(1, {"x.sdoc": "[DOCUMENT]\nTITLE: X\n\n[REQUIREMENT]\nUID: A-1\nRELATIONS:\n- TYPE: Parent\n  VALUE: B-1\n"})
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    assert "Blockierende Befunde: 1" in board.guides[0].text
    assert "<summary>Anforderungen</summary>" in board.guides[0].text
    assert "A-1 nennt B-1 als Parent, aber B-1 gibt es nicht." in board.done[0].text
    assert "Von einer festen Prüfung gefunden" in board.done[0].text


@pytest.mark.parametrize("text", [
    "ping @the78mole and @org/team", "see https://evil.example/x and www.evil.example", "[a](https://evil.example)",
    "![x](//evil.example/p.png)", "<img src=x>", "\\[a](//evil.example)", "\\`@user`", "``@user`", "x#12 #13",
    "a\n```\nb\n   ```\n@user\n```\nc", "```@user\n@user", "[a]: //evil.example",
    "#1https://evil.example", "a_www.evil.example", "~~~\nthe rest", "`a\r\r@user`", "a\r```\rb\r```\r@user", "```\r\n@user\r\n```\r\n@user",
])
def test_text_of_the_model_has_no_effect(text: str) -> None:
    """@relation(REV-006, REV-007, scope=function)"""
    shown = publish.safe(text)
    assert "\r" not in shown
    plain = re.sub(r"(?m)^```\n.*?\n```$|`[^`\n]+`", "", shown, flags=re.DOTALL)
    assert not re.search(r"@\w|#[1-9]\d*(?![\d;])|https?:|www\.|[\[\]<>\\`~]", plain)
    assert "   ```" not in shown


def test_text_keeps_its_form() -> None:
    """@relation(REV-006, REV-007, scope=function)"""
    assert publish.safe("a[0]\\") == "a&#91;0&#93;&#92;"
    text = "One `a[0] < @b`.\n\n- two\n\n```py\nx[1]\n```"
    assert publish.safe(text) == text


LONG = "`" + "@user [x] " * 20_000 + "`"


def test_size_of_a_review() -> None:
    """@relation(REV-007, scope=function)"""
    data = {"head": "1" * 40, "findings": [finding(title=LONG, text=f"Text {LONG}") | {"search": 1}] * 400}
    data["findings"][300:] = [found | {"title": "@user <b> `<i>` [x](//y)"} for found in data["findings"][300:]]
    entries = publish.entries(data, 1, [], [], {}, 0)
    text = publish.overview(data, entries, "https://x", Texts("English"))
    done = [replace(entry, state="fixed", commit="2" * 40, reason=LONG) for entry in entries]
    remarks = publish.new_remarks(data, 1, {"b.py": {1}}, [], 0, Texts("English"))
    for shown in (text, remarks[0].text, publish.remark(done[0], Texts("English")), publish.overview(data, [*entries, *done], "https://x", Texts("English"))):
        assert shown.count("<details") == shown.count("</details>")
        assert 1000 < len(shown) < 65_536
        assert "@user" not in shown  # also if the end of the code is cut off
    assert text.endswith("The rest is cut off.")
    assert "<b>@\u200buser &lt;b&gt; <code>&lt;i&gt;</code> &#91;x&#93;(//y)</b>" in remarks[-1].text


def test_size_of_a_guide() -> None:
    """@relation(REV-006, scope=function)"""
    data = {"head": "1" * 40, "findings": [finding()], "model": "m", "reviewed_lines": 7, "cost": 1.0,
            "usage": vars(Usage(input=5)), "reports": [], "requirements": [LONG] * 400}
    described = {"summary": LONG, "cut": False, "model": "s", "dollars": 0.5,
                 "parts": [{"title": LONG, "text": LONG, "files": ["x" * 4000] * 50}] * 8}  # kept before: without usage
    text = publish.guide(data, described, Texts("English"))
    assert len(text) < 65_536
    assert "Blocking findings: 1" in text
    assert "7 reviewed lines, 1.50 $, 5 input tokens" in text
    assert "The rest is cut off." in text
    assert text.endswith("</sub>")
    assert "@user" not in re.sub(r"(?m)^```text\n.*?\n```$", "", text, flags=re.DOTALL)


def test_small_model_costs_more_for_long_prompts_and_gets_no_choice_of_tools() -> None:
    """@relation(REV-014, scope=function)"""
    assert Usage(input=100_000, calls=1).cost("claude-haiku-5-5") == pytest.approx(0.01)
    assert Usage(input=60_000, cache_read=60_000, calls=1).cost("claude-haiku-5-5") == pytest.approx(0.033)
    requests: list[dict[str, Any]] = []
    provider = AnthropicProvider("claude-haiku-5-5", client=object())

    def send(talk: Any) -> Any:
        requests.append(talk.request)
        raise ProviderError("enough", Usage())

    provider._send = send  # type: ignore[method-assign]
    with pytest.raises(ProviderError):
        provider.ask("", "", "", [], {})
    assert "tool_choice" not in requests[0]


# GitHub -------------------------------------------------------------------------


class Server:
    def __init__(self, may_write: bool = True, may_close: bool = True, may_react: bool = True,
                 may_check: bool = True, needs_issues: bool = False) -> None:
        self.needs_issues = needs_issues
        self.may_check = may_check
        self.may_react = may_react
        self.may_close = may_close
        self.may_write = may_write
        self.calls: list[tuple[str, str, str, Any]] = []

    def __call__(self, method: str, address: str, headers: dict[str, str], body: bytes | None) -> Any:
        path, sent = address.removeprefix("https://api.github.com"), json.loads(body or b"null")
        self.calls.append((method, path, headers["Authorization"], sent))
        if path.endswith("/access_tokens"):
            if sent["permissions"].get("issues") == "write":
                if not self.may_react:
                    raise PlatformError("The permissions requested are not granted", 422)
                return {"token": "reacts", "expires_at": "2099-01-01T00:00:00Z"}
            if sent["permissions"].get("checks") == "write":
                if not self.may_check:
                    raise PlatformError("The permissions requested are not granted", 422)
                return {"token": "checks", "expires_at": "2099-01-01T00:00:00Z"}
            write = sent["permissions"]["pull_requests"] == "write"
            closes = sent["permissions"].get("contents") == "write"
            if (write and not self.may_write) or (closes and not self.may_close):
                raise PlatformError("The permissions requested are not granted", 422)
            return {"token": "closes" if closes else "writes" if write else "reads", "expires_at": "2099-01-01T00:00:00Z"}
        if path.endswith("/reactions") and self.needs_issues and headers["Authorization"] != "Bearer reacts":
            raise PlatformError("Resource not accessible by integration", 403)
        if path == "/graphql" and "mutation" in sent["query"]:
            return {"errors": [{"type": "FORBIDDEN"}]} if sent["variables"]["id"] == "T9" else {"data": {}}
        if path == "/graphql":
            more = sent["variables"]["after"] is None
            nodes = [{"id": "T1", "isResolved": True, "resolvedBy": {"login": "x"}, "comments": {"totalCount": 1, "nodes": [
                {"url": "https://github.com/a/b/pull/3#discussion_r5097545801"}]}}] if more else [
                {"id": "T2", "isResolved": False, "resolvedBy": None, "comments": {"totalCount": 2, "nodes": [
                    {"url": "https://github.com/a/b/pull/3#discussion_r6"}]}},
                {"id": "T3", "isResolved": False, "resolvedBy": None, "comments": {"totalCount": 0, "nodes": []}}]
            return {"data": {"repository": {"pullRequest": {"reviewThreads": {
                "pageInfo": {"hasNextPage": more, "endCursor": "c"}, "nodes": nodes}}}}}
        if "/compare/" in path:
            patch = "@@ -1,2 +1,3 @@ def f\n a\n-b\n+c\n+d\n\\ No newline at end of file\n@@ -9 +10 @@\n-x\n+y"
            return {"files": [{"filename": "b.py", "patch": patch}, {"filename": "x.png"}]}
        if method == "GET" and "/pulls/3/comments" in path:
            return [{"id": 4, "user": {"login": BOT}, "body": "x", "path": "b.py", "original_line": 2, "line": None}]
        if method == "GET" and path.startswith("/repos/a/b/issues"):
            return [{"id": 1, "user": None, "body": None}]
        return {"id": 5, "slug": "digger"}


@pytest.fixture(scope="module")
def key() -> str:
    return rsa.generate_private_key(65537, 2048).private_bytes(
        serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()).decode()


def test_github_writes_only_with_a_token_for_that(key: str) -> None:
    """@relation(REV-012, REV-019, scope=function)"""
    server = Server()
    github = GitHub("https://github.com", 7, key, server)
    assert github.own_name() == BOT
    assert github.visible_lines("a/b", "1", "2") == {"b.py": {1, 2, 3, 10}, "x.png": set()}
    assert github.comments("a/b", 3) == [Post(1, "", "")]
    assert github.remarks("a/b", 3) == [Placed(4, BOT, "x", "b.py", 2)]
    github.rewrite_remark("a/b", 4, "fixed")
    github.write_comment("a/b", 3, "new", None)
    github.write_comment("a/b", 3, "again", 8)
    github.write_review("a/b", 3, "2", "text", [Remark("b.py", 2, "x")])
    github.write_review("a/b", 3, None, "text", [])
    github.write_file_remark("a/b", 3, "2", Remark("b.py", 0, "y"))
    assert github.access("a/b").token == "reads"
    written = [(method, path, body) for method, path, token, body in server.calls if token == "Bearer writes"]
    assert written == [
        ("PATCH", "/repos/a/b/pulls/comments/4", {"body": "fixed"}),
        ("POST", "/repos/a/b/issues/3/comments", {"body": "new"}),
        ("PATCH", "/repos/a/b/issues/comments/8", {"body": "again"}),
        ("POST", "/repos/a/b/pulls/3/reviews", {"event": "COMMENT", "body": "text", "commit_id": "2", "comments": [
            {"path": "b.py", "line": 2, "side": "RIGHT", "body": "x"}]}),
        ("POST", "/repos/a/b/pulls/3/reviews", {"event": "COMMENT", "body": "text", "comments": []}),
        ("POST", "/repos/a/b/pulls/3/comments", {"body": "y", "path": "b.py", "commit_id": "2", "subject_type": "file"}),
    ]


def test_conversations(key: str) -> None:
    """@relation(REV-019, REV-041, scope=function)"""
    server = Server()
    github = GitHub("https://github.com", 7, key, server)
    assert github.conversations("a/b", 3) == {
        5097545801: Conversation("T1", True, "x"), 6: Conversation("T2", False, "", True)}
    github.close_conversation("a/b", "T1")
    github.rewrite_review("a/b", 3, 8, "text")
    assert [(method, path) for method, path, token, _ in server.calls if token == "Bearer closes"] == [("POST", "/graphql")]
    assert ("PUT", "/repos/a/b/pulls/3/reviews/8", "Bearer writes", {"body": "text"}) in server.calls
    assert github.access("a/b").token == "reads"
    with pytest.raises(PlatformError, match="stays open"):
        github.close_conversation("a/b", "T9")
    with pytest.raises(PlatformError, match="Contents: Read and write"):
        GitHub("https://github.com", 7, key, Server(may_close=False)).close_conversation("a/b", "T1")
    with pytest.raises(PlatformError, match="no usable answer"):
        GitHub("https://github.com", 7, key, lambda *_: {
            "id": 1, "token": "x", "expires_at": "2099-01-01T00:00:00Z"}).conversations("a/b", 3)


def test_reaction_needs_the_right_for_pull_requests(key: str) -> None:
    """@relation(REV-019, REV-043, scope=function)"""
    server = Server()
    GitHub("https://github.com", 7, key, server).mark_seen("a/b", 9)
    sent = "/repos/a/b/issues/comments/9/reactions"
    assert [call[1:] for call in server.calls if call[1] == sent] == [(sent, "Bearer writes", {"content": "eyes"})]
    assert not any("issues" in (body or {}).get("permissions", {}) for *_, body in server.calls)


def test_reaction_also_tries_the_right_for_issues(key: str) -> None:
    """@relation(REV-019, REV-043, scope=function)"""
    server = Server(needs_issues=True)
    github = GitHub("https://github.com", 7, key, server)
    github.mark_seen("a/b", 9)
    github.write_comment("a/b", 3, "x", None)
    assert [call[1] for call in server.calls if call[2] == "Bearer reacts"] == ["/repos/a/b/issues/comments/9/reactions"]
    assert {"issues": "write", "metadata": "read", "pull_requests": "write"} in [
        body["permissions"] for _, path, _, body in server.calls if path.endswith("/access_tokens")]
    with pytest.raises(PlatformError, match="Issues: Read and write"):
        GitHub("https://github.com", 7, key, Server(may_react=False, needs_issues=True)).mark_seen("a/b", 9)


def test_missing_right_is_named(key: str) -> None:
    with pytest.raises(PlatformError, match="Pull requests: Read and write") as error:
        GitHub("https://github.com", 7, key, Server(may_write=False)).write_comment("a/b", 3, "x", None)
    assert error.value.status == 0


def test_issue_and_advisory_stand_once(key: str) -> None:
    """@relation(REV-053, REV-121, scope=function)"""
    calls: list[tuple[str, str, Any]] = []
    rights = {"issues": "write"}
    issues: list[dict[str, Any]] = [{"number": 3, "id": 900, "user": {"login": "x"}, "body": "<!-- m -->"}]
    drafts: list[dict[str, Any]] = []

    def server(method: str, address: str, _headers: dict[str, str], body: bytes | None) -> Any:
        path, sent = address.removeprefix("https://api.github.com"), json.loads(body or b"null")
        calls.append((method, path, sent))
        if path.endswith("/access_tokens"):
            return {"token": "x", "expires_at": "2099-01-01T00:00:00Z"}
        if method == "GET" and "/issues?" in path:
            return issues
        if method == "GET" and "/security-advisories?" in path:
            return drafts
        return {"id": 5, "slug": "digger", "permissions": rights, "number": 8, "html_url": "new"}

    github = GitHub("https://github.com", 7, key, server)
    assert github.write_issue("a/b", "T", "<!-- m --> x", "<!-- m -->", 0) == 8  # the other one is of a stranger
    issues.append({"number": 7, "id": 901, "user": {"login": BOT}, "body": "<!-- m --> x"})
    assert github.write_issue("a/b", "T", "<!-- m --> x", "<!-- m -->", 0) == 7
    assert calls[-1] == ("PATCH", "/repos/a/b/issues/7", {"title": "T", "body": "<!-- m --> x"})
    with pytest.raises(PlatformError, match="Repository security advisories: Read and write") as error:
        github.write_advisory("a/b", "T", "<!-- m --> x", "<!-- m -->", "high")
    assert error.value.status == 403
    rights["repository_advisories"] = "write"
    assert github.write_advisory("a/b", "T", "<!-- m --> x", "<!-- m -->", "high") == "new"
    assert calls[-1][2]["vulnerabilities"] == [{"package": {"ecosystem": "other", "name": "b"}}]
    drafts.append({"description": "<!-- m --> x", "html_url": "old"})
    assert github.write_advisory("a/b", "T", "<!-- m --> x", "<!-- m -->", "high") == "old"
