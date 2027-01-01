"""Repositories of the GitHub App: finding them, activating them on the web page, and their first settings file."""

from __future__ import annotations

import base64
import json
import re
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlsplit

import pytest
from test_service import NONE, World, key  # noqa: F401 (key is a fixture)
from test_web import NEW_TAB, NOW, Site, site  # noqa: F401 (site is a fixture)

from clawdigger import starter
from clawdigger.control import PUBLISH, QUIET, Control, Found, Setup
from clawdigger.github import GitHub
from clawdigger.platform import PlatformError
from clawdigger.settings import REPO_FILE, Unknown
from clawdigger.wake import Wake

PULL = "https://github.com/c/d/pull/9"


class Installed(World):
    """The settings name a/b. The app is also installed in c/d."""

    def __init__(self, folder: Path) -> None:
        super().__init__(folder, f"wake: {folder}/wake\n")
        (folder / "wake").mkdir()
        self.settings.control.mkdir()
        self.control = Control(self.settings.control)
        self.notes = Wake(self.settings.wake)
        self.installed: Any = {"a/b": "main", "c/d": "dev"}
        self.searches = 0
        self.proposed: list[str] = []
        self.refusal: PlatformError | None = None
        self.shown: list[str] = []
        github: Any = self.github
        github.installed = self.answer_installed
        github.propose_file = self.propose
        github.own_name = lambda: "digger[bot]"
        github.show_check = self.show

    def answer_installed(self) -> dict[str, str]:
        self.searches += 1
        if isinstance(self.installed, Exception):
            raise self.installed
        return self.installed

    def propose(self, repository: str, path: str, *_more: str) -> str:
        assert path == REPO_FILE
        if self.refusal:
            raise self.refusal
        self.proposed.append(repository)
        return PULL

    def show(self, _repository: str, _head: str, _job: int, _run: int | None, _address: str, check: Any) -> int:
        self.shown.append(check.status)
        return 7

    def jobs_of(self, repository: str) -> list[str]:
        return [job.state for job in reversed(self.store.jobs()) if job.repository == repository]


@pytest.fixture
def world(tmp_path: Path) -> Installed:
    return Installed(tmp_path)


def test_new_repositories_are_found_but_nothing_happens_there(world: Installed) -> None:
    """@relation(REV-085, REV-086, scope=function)"""
    world.service.update_repositories()
    assert world.control.found() == Found(world.now, {"a/b": "main", "c/d": "dev"})
    world.push(1, {"b.py": "b = 1\n"})
    world.answers = [NONE] * 9
    world.round()
    assert world.jobs_of("c/d") == []
    assert not world.store.is_known("c/d")
    assert world.proposed == []
    with pytest.raises(ValueError, match="not activated"):
        world.service.request("c/d", 1, force=False)


def test_list_is_renewed_regularly_and_on_request(world: Installed) -> None:
    """@relation(REV-085, scope=function)"""
    world.service.update_repositories()
    world.service.update_repositories()
    assert world.searches == 1
    world.control.search()
    world.service.update_repositories()
    assert (world.searches, world.control.is_searching) == (2, False)
    before = world.control.found()
    world.now += 600
    world.installed = PlatformError("GET /app: 500", 500)
    world.service.update_repositories()
    assert world.control.found() == Found(before.at, before.branches, "GET /app: 500")


def test_activated_repository_is_reviewed(world: Installed) -> None:
    """@relation(REV-086, REV-128, scope=function)"""
    world.push(1, {"b.py": "b = 1\n"})
    world.control.activate("c/d", QUIET)
    world.service.update_repositories()
    world.service.poll()
    assert world.jobs_of("c/d") == []  # what was open before is left out
    world.push(2, {"c.py": "c = 1\n"})
    world.answers = [NONE] * 9
    world.round()
    assert world.jobs_of("c/d") == ["done"]
    assert world.store.next_post(world.now) is None
    assert world.proposed == []  # writes nothing


def test_deactivated_repository_starts_anew(world: Installed) -> None:
    """@relation(REV-128, scope=function)"""
    world.control.activate("c/d", PUBLISH)
    world.service.poll()
    world.push(1, {"b.py": "b = 1\n"})
    world.service.poll()
    world.control.deactivate("c/d")
    world.service.update_repositories()
    assert world.jobs_of("c/d") == ["skipped"]
    assert not world.store.is_known("c/d")
    assert world.shown[-1] == "completed"  # and no check waits for ever
    world.push(2, {"c.py": "c = 1\n"})
    world.service.poll()
    assert world.jobs_of("c/d") == ["skipped"]
    world.control.activate("c/d", PUBLISH)
    world.service.poll()
    world.push(3, {"d.py": "d = 1\n"})
    world.service.poll()
    assert world.jobs_of("c/d") == ["skipped", "waiting"]


def test_what_was_opened_in_the_meantime_is_left_out(world: Installed) -> None:
    """Also if the service has known the repository all the time, and also after the next push.

    @relation(REV-128, scope=function)
    """
    world.control.activate("c/d", QUIET)
    world.service.poll()
    world.push(1, {"b.py": "b = 1\n"})
    world.answers = [NONE] * 9
    world.round()
    assert world.jobs_of("c/d") == ["done"]
    world.control.deactivate("c/d")
    world.push(2, {"c.py": "c = 1\n"})
    world.control.activate("c/d", QUIET)
    world.service.poll()
    for number in (1, 2):
        world.push(number, {"b.py": "b = 2\n"})
    world.service.poll()
    assert world.jobs_of("c/d") == ["done"]
    assert not world.control.begins_anew("c/d")


def test_checks_are_finished_before_a_repository_is_forgotten(world: Installed) -> None:
    """@relation(REV-128, scope=function)"""
    world.control.activate("c/d", PUBLISH)
    world.service.poll()
    world.push(1, {"b.py": "b = 1\n"})
    world.service.poll()
    world.now += 360
    world.answers = [NONE] * 9
    assert world.shown == ["queued"]
    keep = world.store.keep_review

    def deactivated_meanwhile(*args: Any, **more: Any) -> None:
        world.control.deactivate("c/d")
        keep(*args[:-1], False, **more)

    world.store.keep_review = deactivated_meanwhile  # type: ignore[method-assign]
    world.service.work()
    show = world.github.show_check  # type: ignore[attr-defined]

    def down(*_args: Any) -> int:
        raise PlatformError("down", 502)

    world.github.show_check = down  # type: ignore[attr-defined]
    world.service.update_repositories()
    assert world.store.is_known("c/d")
    world.github.show_check = show  # type: ignore[attr-defined]
    world.now += 300
    world.service.update_repositories()
    assert world.shown == ["queued", "completed"]
    assert not world.store.is_known("c/d")


def test_whole_repository_is_stopped_once(world: Installed) -> None:
    """@relation(REV-128, scope=function)"""
    world.control.activate("c/d", QUIET)
    world.service.poll()
    number = world.store.offer("c/d", "c" * 40, "Whole", False, [(5, ("a.py",)), (5, ("b.py",))], [], 1.0, world.now)
    job = world.store.job(number)
    assert job
    world.store.start_whole(job, world.now, True)
    assert world.store.begin_part(job, 1)
    world.control.deactivate("c/d")
    world.service.update_repositories()
    world.store.postpone(job, world.now + 30, "")
    world.service.update_repositories()
    job = world.store.job(number)
    assert job
    assert (job.state, job.ready_at) == ("waiting", world.now + 30)
    assert world.store.parts(job)["open"] == 1  # only the one that has begun


def test_what_has_begun_is_finished_first(world: Installed) -> None:
    """@relation(REV-128, scope=function)"""
    world.control.activate("c/d", QUIET)
    world.service.poll()
    world.push(1, {"b.py": "b = 1\n"})
    world.service.poll()
    world.now += 360
    assert world.store.next_job(world.now)
    job = world.store.next_job(world.now)
    assert job
    world.control.deactivate("c/d")
    world.service.update_repositories()
    assert world.store.is_known("c/d")
    world.store.finish(job, "done")
    world.service.update_repositories()
    assert not world.store.is_known("c/d")


def test_settings_of_the_installation_stay(world: Installed) -> None:
    """@relation(REV-086, scope=function)"""
    (world.settings.control / "active-a%2Fb").write_text("publish ended")
    world.service.update_repositories()
    assert world.store.is_known("a/b")
    assert world.proposed == []


def test_webhook_only_counts_where_the_service_is_active(world: Installed) -> None:
    """@relation(REV-086, scope=function)"""
    world.control.activate("c/d", QUIET)
    for name in ("c/d", "e/f"):
        world.notes.name(name)
    world.service.wake()
    assert world.store.is_known("c/d")
    assert list(world.settings.wake.iterdir()) == []


# The settings file in the repository ------------------------------------------


def test_pull_request_for_the_settings_comes_once(world: Installed) -> None:
    """@relation(REV-087, scope=function)"""
    world.control.activate("c/d", PUBLISH)
    for _ in range(3):
        world.service.update_repositories()
        world.now += 600
    assert world.proposed == ["c/d"]
    assert world.control.setup("c/d") == Setup(pull=PULL)
    assert world.control.setup("a/b") == Setup()  # named in the settings, so only the link
    world.push(1, {REPO_FILE: "effort: low\n"})
    world.github.file = lambda _repository, path: "" if path == REPO_FILE else None  # type: ignore[method-assign]
    world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(exists=True)


def test_an_older_version_can_read_the_state(world: Installed) -> None:
    """Without the folder, nothing new is written. @relation(REV-087, scope=function)"""
    world.control.keep_setup("c/d", Setup(exists=True))
    assert world.control._read(world.control._setup_file("c/d")).keys() == {"exists", "pull", "refused", "removed"}


def test_settings_in_the_folder(world: Installed, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-106, scope=function)"""
    files = {".clawdigger/config.yml": ""}
    world.github.file = lambda _repository, path: files.get(path)  # type: ignore[method-assign]
    world.control.activate("c/d", PUBLISH)
    world.service.update_repositories()
    assert world.proposed == []
    assert world.control.setup("c/d") == Setup(exists=True, file=".clawdigger/config.yml")
    files[REPO_FILE] = ""
    world.now += 3600
    world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(exists=True, overruled=".clawdigger/config.yml")
    assert "c/d: .clawdigger/config.yml has no effect, because .clawdigger.yml exists, too" in caplog.text


def test_unknown_entries_in_the_settings(world: Installed, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-136, scope=function)"""
    files = {REPO_FILE: "effort: low\nnew: 1\n"}
    world.github.file = lambda _repository, path: files.get(path)  # type: ignore[method-assign]
    world.control.activate("c/d", PUBLISH)
    world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(exists=True, unknown=(Unknown(2, "new"),))
    assert "c/d: .clawdigger.yml, line 2: left out, because this version does not know it: new" in caplog.text
    files[REPO_FILE] = "effort: 1\n"  # an error, which the next review reports
    world.now += 3600
    world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(exists=True)


def test_an_older_version_can_read_the_state_with_unknown_entries(world: Installed) -> None:
    setup = Setup(exists=True, unknown=(Unknown(2, "new"),))
    world.control.keep_setup("c/d", setup)
    assert world.control.setup("c/d") == setup
    assert "unknown" not in world.control._read(world.control._setup_file("c/d"))


def test_state_of_a_newer_version_is_readable(world: Installed) -> None:
    world.control._write(world.control._setup_file("c/d"), '{"exists": true, "invented_later": 1}')
    assert world.control.setup("c/d") == Setup(exists=True)


def test_removed_settings_file_is_not_proposed(world: Installed) -> None:
    """@relation(REV-087, scope=function)"""
    world.control.activate("c/d", PUBLISH)
    read = world.github.file
    world.github.file = lambda _repository, _path: ""  # type: ignore[method-assign]
    world.service.update_repositories()
    world.github.file = read  # type: ignore[method-assign]
    for _ in range(2):
        world.now += 600
        world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(removed=True)
    assert world.proposed == []


def test_without_the_right_there_is_a_link(world: Installed) -> None:
    """@relation(REV-087, scope=function)"""
    world.control.activate("c/d", PUBLISH)
    world.refusal = PlatformError("no permission", 403)
    world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(refused="no permission")
    world.now += 600
    world.refusal = PlatformError("busy", 502)
    world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(refused="no permission")
    world.now += 600
    world.refusal = None
    world.service.update_repositories()
    assert world.control.setup("c/d") == Setup(pull=PULL)


def test_link_proposes_the_default_settings() -> None:
    """GitHub refuses addresses over 8 KB. @relation(REV-087, REV-090, scope=function)"""
    assert len(starter.link("https://github.com", "c" * 39 + "/" + "d" * 100, "b" * 100)) < 7000
    query = parse_qs(urlsplit(starter.link("https://github.com", "c/d", "dev")).query)
    assert query == {"filename": [REPO_FILE], "value": [starter.TEXT]}


# GitHub ------------------------------------------------------------------------


class Api:
    """Plays the part of GitHub that knows branches, files and pull requests."""

    def __init__(self, right: bool = True) -> None:
        self.right = right
        self.calls: list[tuple[str, str, Any]] = []
        self.things: dict[str, Any] = {
            "/repos/c/d/installation": {"id": 5}, "/repos/c/d": {"default_branch": "dev"},
            "/repos/c/d/git/ref/heads/dev": {"object": {"sha": "123"}},
            "/repos/c/d/pulls?head=c:clawdigger%2Fsettings&state=all": []}

    def __call__(self, method: str, address: str, _headers: dict[str, str], body: bytes | None) -> Any:
        path = address.removeprefix("https://api.github.com")
        data = json.loads(body or b"null")
        self.calls.append((method, path, data))
        if path.endswith("/access_tokens"):
            if "contents" in data["permissions"] and not self.right:
                raise PlatformError("not granted", 422)
            return {"token": "t", "expires_at": "2099-01-01T00:00:00Z"}
        if method == "POST" and path.endswith("/git/refs"):
            self.things["/repos/c/d/git/ref/heads/clawdigger/settings"] = {}
        if method != "GET":
            return {"html_url": PULL}
        if path not in self.things:
            raise PlatformError(f"{path}: 404", 404)
        return self.things[path]

    def written(self) -> list[tuple[str, str]]:
        return [call[:2] for call in self.calls if call[0] != "GET" and "access_tokens" not in call[1]]


def propose(api: Api, private: str) -> str:
    return GitHub("https://github.com", 7, private, api).propose_file(
        "c/d", REPO_FILE, "text", starter.BRANCH, "title", "body")


def test_file_is_proposed(key: tuple[str, Any]) -> None:  # noqa: F811
    """@relation(REV-087, scope=function)"""
    api = Api()
    assert propose(api, key[0]) == PULL
    assert api.written() == [("POST", "/repos/c/d/git/refs"), ("PUT", f"/repos/c/d/contents/{REPO_FILE}"),
                             ("POST", "/repos/c/d/pulls")]
    file, pull = (call[2] for call in api.calls if call[0] == "PUT" or call[1].endswith("/pulls"))
    assert (base64.b64decode(file["content"]), file["branch"]) == (b"text", "clawdigger/settings")
    assert (pull["head"], pull["base"]) == ("clawdigger/settings", "dev")


def test_proposal_goes_on_and_is_not_repeated(key: tuple[str, Any]) -> None:  # noqa: F811
    """@relation(REV-087, scope=function)"""
    api = Api()
    api.things["/repos/c/d/git/ref/heads/clawdigger/settings"] = {}
    api.things[f"/repos/c/d/contents/{REPO_FILE}?ref=clawdigger%2Fsettings"] = {}
    propose(api, key[0])
    assert api.written() == [("POST", "/repos/c/d/pulls")]
    api = Api()
    api.things["/repos/c/d/pulls?head=c:clawdigger%2Fsettings&state=all"] = [{"html_url": "closed"}]
    assert (propose(api, key[0]), api.written()) == ("closed", [])


def test_missing_right_is_named(key: tuple[str, Any]) -> None:  # noqa: F811
    """@relation(REV-087, scope=function)"""
    with pytest.raises(PlatformError, match='"Contents" and "Pull requests: Read and write"') as error:
        propose(Api(right=False), key[0])
    assert error.value.status == 403


def test_all_repositories_of_all_installations(key: tuple[str, Any]) -> None:  # noqa: F811
    """@relation(REV-085, scope=function)"""
    def page(names: list[str]) -> dict[str, Any]:
        return {"repositories": [{"full_name": name, "default_branch": "main"} for name in names]}

    api = Api()
    many = [f"c/r{number}" for number in range(100)]
    api.things |= {
        "/app/installations?per_page=100&page=1": [{"id": 5}, {"id": 6, "suspended_at": "2026-01-01T00:00:00Z"}],
        "/installation/repositories?per_page=100&page=1": page(many),
        "/installation/repositories?per_page=100&page=2": page(["c/d", "c/<b>"])}
    assert list(GitHub("https://github.com", 7, key[0], api).installed()) == [*many, "c/d"]
    assert [call[2] for call in api.calls if call[0] == "POST"] == [{"permissions": {"metadata": "read"}}]


# The web page ------------------------------------------------------------------


@pytest.fixture
def control(site: Site) -> Control:  # noqa: F811
    control = Control(site.control)
    control.keep_found(Found(NOW - 60, {"a/b": "main", "c/d": "dev"}))
    return control


def test_activate_and_deactivate_on_the_page(site: Site, control: Control) -> None:  # noqa: F811
    """@relation(REV-086, scope=function)"""
    _, page = site.get("/repositories")
    assert page.count("not activated") == 1
    assert page.index("a/b") < page.index("c/d")
    _, page = site.get("/repositories/c/d")
    assert "The service does nothing here." in page
    assert "Whole repository" not in page
    assert [site.send(f"action={name}", "/repositories/c/d") for name in ("pause", "deep", "deactivate")] == [400] * 3
    assert site.send("action=activate", "/repositories/c/d") == 303
    assert control.activated() == {"c/d": PUBLISH}
    assert "not activated" not in site.get("/repositories")[1]
    _, page = site.get("/repositories/c/d")
    assert 'value="deactivate"' in page
    assert "Whole repository" in page
    assert site.send("action=activate", "/repositories/c/d") == 400
    assert site.send("action=pause", "/repositories/c/d") == 303
    assert site.send("action=deactivate", "/repositories/c/d") == 303
    assert (control.activated(), control.deactivated()) == ({}, {"c/d": PUBLISH})
    assert site.send("action=quiet", "/repositories/c/d") == 303
    assert (control.activated(), control.paused_since("c/d")) == ({"c/d": QUIET}, None)
    assert "nothing is written on GitHub" in site.get("/repositories/c/d")[1]


def test_repository_of_the_settings_is_only_paused(site: Site, control: Control) -> None:  # noqa: F811
    """@relation(REV-086, scope=function)"""
    assert 'value="deactivate"' not in site.get("/repositories/a/b")[1]
    assert site.send("action=deactivate") == site.send("action=activate") == 400
    control.keep_found(Found(NOW, {"c/d": "dev"}))
    assert "The GitHub App is not installed here." in site.get("/repositories")[1]


def test_new_list_is_asked_for(site: Site, control: Control) -> None:  # noqa: F811
    """@relation(REV-085, scope=function)"""
    assert site.send("action=search", "/repositories") == 303
    assert control.is_searching
    assert "The service asks GitHub for the list." in site.get("/repositories")[1]
    assert site.send("action=pause", "/repositories") == 400
    control.keep_found(Found(0.0, None, "<b>"))
    assert "could not be updated: &lt;b&gt;" in site.get("/repositories")[1]


def test_state_of_the_settings_file(site: Site, control: Control) -> None:  # noqa: F811
    """@relation(REV-087, scope=function)"""
    control.activate("c/d", PUBLISH)

    def shown(setup: Setup) -> str:
        control.keep_setup("c/d", setup)
        return site.get("/repositories/c/d")[1]

    assert "looks for .clawdigger.yml" in site.get("/repositories/c/d")[1]
    assert "/c/d/blob/HEAD/.clawdigger.yml" in shown(Setup(exists=True))
    assert "two settings files" not in shown(Setup(exists=True))
    assert "/c/d/blob/HEAD/.clawdigger/config.yml" in shown(Setup(exists=True, file=".clawdigger/config.yml"))
    assert "Only .clawdigger.yml counts, and .clawdigger/config.yml has no effect." in shown(
        Setup(exists=True, overruled=".clawdigger/config.yml"))
    assert "Unknown settings" not in site.get("/repositories")[1]
    page = shown(Setup(exists=True, unknown=(Unknown(3, "rules: <b>"),)))
    assert "does not know these entries" in page and "<li>Line 3: <code>rules: &lt;b&gt;</code></li>" in page
    assert "only a person approves" not in page
    assert "Unknown settings" in site.get("/repositories")[1]
    assert "only a person approves" in shown(Setup(exists=True, unknown=(Unknown(3, "approve.x"),)))
    assert f'<a href="{PULL}" {NEW_TAB}>' in shown(Setup(pull=PULL))
    page = shown(Setup(refused="<no right>"))
    assert "&lt;no right&gt;" in page
    assert re.search(r'href="https://github\.com/c/d/new/dev\?filename=\.clawdigger\.yml&amp;value=', page)
