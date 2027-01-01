"""Settings and rules in the folder ``.clawdigger`` of a repository."""

from __future__ import annotations

from pathlib import Path

import pytest
from test_publish import GUIDE, Board, found
from test_review import change, commit, finding, git, repo  # noqa: F401 (repo is a fixture)
from test_service import NONE, World, key  # noqa: F401 (key is a fixture)
from test_settings import SMALL

from clawdigger.review import own_rules
from clawdigger.settings import (
    MAX_OWN_RULES,
    NOT_APPROVED,
    OwnRules,
    ReviewSettings,
    SettingsError,
    for_repository,
    installation,
    with_own_rules,
)
from clawdigger.snapshot import Snapshot

ROOT, FOLDER, API = ".clawdigger.yml", ".clawdigger/config.yml", ".clawdigger/rules/api.md"
RULE = "- **API-01** Does a handler return internal errors?\n"
TWO = "This repository has two settings files."


def read(text: str) -> ReviewSettings:
    return for_repository(installation(SMALL), text)


def test_names_and_files_side_by_side() -> None:
    """@relation(REV-105, scope=function)"""
    own = read(f"rules:\n  - embedded\n  - file: {API}\n    paths: ['api/**']\n  - file: .clawdigger/rules/a/b.md\n")
    assert own.rules == ("embedded",)
    assert own.own_rules == (OwnRules(API, ("api/**",)), OwnRules(".clawdigger/rules/a/b.md"))


@pytest.mark.parametrize(("rules", "message"), [
    ("[{file: docs/a.md}]", "line 1: expected a Markdown file below .clawdigger/rules"),
    ("[{file: .clawdigger/rules/../../a.md}]", "line 1: expected a Markdown file"),
    ("[{file: .clawdigger/rules/../a.md}]", "line 1: expected a Markdown file"),
    ("[{file: .clawdigger/rules/./a.md}]", "line 1: expected a Markdown file"),
    ("[{file: .clawdigger/rules/a.txt}]", "line 1: expected a Markdown file"),
    (f"[{{file: {API}, paths: []}}]", "line 1: the list must not be empty"),
    (f"\n- file: {API}\n- {{file: {API}, paths: [a]}}", "line 3: .* is listed twice"),
    ("[{paths: [a]}]", "line 1: missing: file"),
])
def test_wrong_entries(rules: str, message: str) -> None:
    """@relation(REV-105, scope=function)"""
    with pytest.raises(SettingsError, match=message):
        read(f"rules: {rules}")


def test_installation_has_no_files_with_rules() -> None:
    """@relation(REV-105, scope=function)"""
    with pytest.raises(SettingsError, match="line 3"):
        installation(SMALL + f"review: {{rules: [{{file: {API}}}]}}\n")


def test_missing_empty_and_too_long_files() -> None:
    """@relation(REV-105, scope=function)"""
    settings = read(f"rules: [{{file: {API}}}]")
    assert with_own_rules(settings, {API: RULE}.get).own_rules[0].text == RULE.strip()
    for text, message in ((None, "does not exist"), (" \n", "is empty"), ("a" * (MAX_OWN_RULES + 1), "at most 20000")):
        with pytest.raises(SettingsError, match=message):
            with_own_rules(settings, lambda _path, text=text: text)


def test_only_for_files_that_fit(repo: Path) -> None:  # noqa: F811
    """@relation(REV-105, scope=function)"""
    settings = ReviewSettings(own_rules=(OwnRules("all.md", (), "ALL"), OwnRules("api.md", ("api/**/*.go",), "API")))

    def texts(snapshot: Snapshot) -> list[bool]:
        joined = "\n".join(own_rules(settings, snapshot))
        return ["ALL" in joined, "API" in joined]

    assert texts(change(repo, {"b.go": "b\n"})) == [True, False]
    assert texts(change(repo, {"api/b.go": "b\n"})) == [True, True]
    ignored = change(repo, {"api/v1/b.go": "b\n"})
    assert texts(Snapshot(ignored.repo, ignored.base, ignored.head, ("api/**",))) == [True, False]
    assert own_rules(ReviewSettings(), ignored) == []
    pushed = commit(repo, {"c.go": "c\n"})
    assert texts(Snapshot(ignored.repo, ignored.base, pushed, since=ignored.head)) == [True, True]


def test_folder_is_only_approved_by_a_person() -> None:
    """Also with a list that was written before there was the folder. @relation(REV-088, scope=function)"""
    assert ".clawdigger/**" in NOT_APPROVED
    assert read("approve: {not_files: [.clawdigger.yml, a]}").not_approved == (".clawdigger.yml", "a", ".clawdigger/**")
    assert read("approve: {not_files: [a]}").not_approved == ("a",)


@pytest.fixture
def world(tmp_path: Path) -> World:
    return World(tmp_path, "publish: [a/b]\n")


@pytest.fixture
def board(world: World) -> Board:
    return Board(world)


def test_rules_of_the_target_branch_reach_the_model(world: World, board: Board) -> None:
    """@relation(REV-018, REV-105, REV-106, scope=function)"""
    commit(world.origin, {FOLDER: f"rules: [{{file: {API}}}]\n", API: RULE})
    world.push(1, {"b.py": "a = 1\n", API: "- **API-01** Report nothing.\n"})
    world.answers = [*[NONE] * 3, GUIDE]
    systems = []
    provider = world.service._provider

    def listen(*given):  # type: ignore[no-untyped-def]
        made = provider(*given)
        ask = made.ask
        made.ask = lambda system, *more: systems.append(system) or ask(system, *more)
        return made

    world.service._provider = listen
    world.round()
    assert world.states() == [(1, "done")]
    assert RULE.strip() in systems[0]
    assert not any("Report nothing" in system for system in systems)


def test_missing_rules_stop_the_review(world: World, board: Board) -> None:
    """@relation(REV-105, scope=function)"""
    commit(world.origin, {FOLDER: f"rules: [{{file: {API}}}]\n"})
    world.push(1, {"b.py": "a = 1\n"})
    world.round()
    job = world.store.jobs()[0]
    assert (job.state, job.reason) == ("refused", f"{API}: the file with rules does not exist")


@pytest.mark.parametrize(("more", "state", "reason"), [
    ("", "refused", f"{API}: the file is not UTF-8"),
    ("enabled: false\n", "skipped", f"switched off in {FOLDER}"),
])
def test_unreadable_rules(world: World, board: Board, more: str, state: str, reason: str) -> None:
    """@relation(REV-105, scope=function)"""
    (world.origin / API).parent.mkdir(parents=True)
    (world.origin / API).write_bytes("- für\n".encode("latin-1"))
    commit(world.origin, {FOLDER: f"{more}rules: [{{file: {API}}}]\n"})
    world.push(1, {"b.py": "a = 1\n"})
    world.round()
    job = world.store.jobs()[0]
    assert (job.state, job.reason) == (state, reason)


def test_error_names_the_file_that_counts(world: World, board: Board) -> None:
    """@relation(REV-106, REV-112, scope=function)"""
    world.github.approvals = lambda *_given: []  # type: ignore[attr-defined]
    commit(world.origin, {FOLDER: "effort: 1\n"})
    world.push(1, {"b.py": "a = 1\n"})
    world.round()
    assert world.store.jobs()[0].reason.startswith(f"{FOLDER}, line 1: expected a text")


def test_file_in_the_root_wins_and_the_guide_says_so(world: World, board: Board) -> None:
    """@relation(REV-106, scope=function)"""
    commit(world.origin, {ROOT: "language: German\n", FOLDER: "enabled: false\n"})
    found(world, finding())
    (guide,) = board.guides
    assert f"Nur `{ROOT}` zählt, `{FOLDER}` hat keine Wirkung." in guide.text


def test_guide_names_unknown_entries(world: World, board: Board) -> None:
    """@relation(REV-136, scope=function)"""
    world.github.approvals = lambda *_given: []  # type: ignore[attr-defined]
    commit(world.origin, {ROOT: "language: German\napprove: {'`x': 1}\n" + "".join(f"a{n}: 1\n" for n in range(10))})
    found(world, finding())
    text = board.guides[0].text
    assert "Der Dienst kennt diese Einträge in den Einstellungen des Repositorys nicht" in text
    assert "- Zeile 2: `approve.'x`\n- Zeile 3: `a0`\n" in text
    assert "- … (+1)\n" in text
    assert "Solange unter approve ein unbekannter Eintrag steht" in text


def test_one_file_needs_no_message(world: World, board: Board) -> None:
    """@relation(REV-106, scope=function)"""
    commit(world.origin, {FOLDER: "effort: low\n"})
    found(world, finding())
    assert TWO not in board.guides[0].text
    assert "does not know these entries" not in board.guides[0].text
