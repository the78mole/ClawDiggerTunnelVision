"""The API and the MCP server: who gets in, and what a key gets to see. And the page on which people create the keys."""

from __future__ import annotations

import http.client
import json
import re
from collections.abc import Iterator
from datetime import datetime
from pathlib import Path
from typing import Any
from urllib.parse import urlencode

import pytest
import yaml
from running import Running
from starlette.testclient import TestClient
from test_review import finding
from test_signin import HASH, PASSWORD

from clawdigger import api, swagger
from clawdigger import site as web_site
from clawdigger.access import NONE, READ, WRITE, Creator, Rights, Tokens
from clawdigger.control import Control
from clawdigger.provider import Usage
from clawdigger.settings import Settings, installation
from clawdigger.store import Job, Store

NOW = 1_800_000_000.0
DAY = 24 * 3600
MOLE = Creator("mole")
HOLE = {"title": "SQL injection", "text": "An attacker can read everything", "security": True}


class Place:
    """An installation with two repositories, and its API."""

    def __init__(self, folder: Path) -> None:
        self.now = NOW
        for name in ("control", "tokens"):
            (folder / name).mkdir()
        (folder / "secret").write_text("very-secret")
        self.folder = folder
        self.store = Store(folder / "clawdigger.sqlite3")
        self.settings = self.configure("accounts: [77, digger]")
        self.tokens = Tokens(self.settings.tokens)

    def configure(self, accounts: str, password: bool = True) -> Settings:
        by_password = f"password: {{name: mole, hash: '{HASH}'}}, " if password else ""
        return installation(
            "github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b, a/Secret]\npublish: [a/b]\n"
            f"data: {self.folder}\ncontrol: {self.folder / 'control'}\ntokens: {self.folder / 'tokens'}\n"
            f"api: {{names: [api.lan]}}\nweb: {{address: 'https://digger.lan', names: [digger.lan], sign_in: {{{by_password}"
            f"github: {{client_id: Iv1, client_secret_file: {self.folder / 'secret'}, {accounts}}}}}}}\n")

    def token(self, api: str = READ, mcp: str = READ, security: bool = False, repositories: tuple[str, ...] | None = None,
              creator: Creator = MOLE) -> str:
        rights = Rights(api, mcp, security, repositories)
        return self.tokens.create("test", rights, creator, self.now, self.now + 90 * DAY)[1]

    def client(self, token: str = "", settings: Settings | None = None) -> TestClient:
        headers = {"Authorization": f"Bearer {token}"} if token else {}
        return TestClient(api.app(settings or self.settings, lambda: self.now), base_url="http://api.lan", headers=headers)

    def review(self, repository: str, number: int, *findings: dict[str, Any], written: bool = False,
               messages: tuple[dict[str, Any], ...] = (), dropped: tuple[dict[str, Any], ...] = (), **more: Any) -> Job:
        job = self.store.job(self.store.add_job(repository, number, f"{number:040}", "t", "Title", "", now=NOW - 60,
                                                ready_at=NOW, requested=True) or 0)
        assert job
        usage = Usage(input=1000, output=10)
        self.store.spend(job, "claude-sonnet-5-6", usage, NOW - 60)
        self.store.keep_review(job, "claude-sonnet-5-6", 12, 0.5, {
            "verdict": "open", "usage": vars(usage), "findings": list(findings), "fixed": [], "requirements": [],
            "dropped": [{"finding": found, "reason": "no"} for found in dropped],
            "reports": [{"tool": "ruff", "files": 1, "state": "ran", "messages": list(messages)}]} | more, "", NOW - 60, written)
        if written:
            self.store.finish_post(job.id, "done")
        return job


@pytest.fixture
def place(tmp_path: Path) -> Place:
    return Place(tmp_path)


# Who gets in -----------------------------------------------------------------


@pytest.mark.parametrize("path", ["/api/v1/status", "/api/v1/docs/x", "/mcp", "/"])
def test_nothing_without_a_token(place: Place, path: str) -> None:
    """@relation(REV-095, scope=function)"""
    good = place.token()
    wrong = good[:-1] + ("A" if good[-1] != "A" else "B")
    with place.client() as client:
        for header in (None, "Bearer", "Bearer x", f"Basic {good}", f"Bearer {wrong}", f"Bearer ../{good}", "Bearer \xe4"):
            answer = client.get(path, headers={"Authorization": header.encode("latin-1")} if header else {})
            assert (answer.status_code, answer.headers["WWW-Authenticate"]) == (401, "Bearer"), header


def test_a_token_ends(place: Place, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-130, scope=function)"""
    token = place.token()
    with place.client(token) as client:
        assert client.get("/api/v1/status").status_code == 200
        place.now += 90 * DAY
        assert client.get("/api/v1/status").status_code == 401
    assert "it has ended" in caplog.text
    assert token not in caplog.text


def test_a_revoked_token_ends_at_once(place: Place) -> None:
    """@relation(REV-095, scope=function)"""
    token = place.token()
    with place.client(token) as client:
        assert client.get("/api/v1/status").status_code == 200
        place.tokens.revoke(place.tokens.of(MOLE)[0])
        assert client.get("/api/v1/status").status_code == 401
    assert place.tokens.get("../control/found", MOLE) is None


def test_a_token_ends_with_the_rights_of_its_creator(place: Place) -> None:
    """@relation(REV-130, scope=function)"""
    Control(place.settings.control).is_listed(["digger"], 88, "digger")  # as at the first sign-in
    for creator, changed in ((MOLE, place.configure("accounts: [77]", password=False)),
                             (Creator("other", 77), place.configure("accounts: [digger]")),
                             (Creator("digger", 88), place.configure("accounts: [77]"))):
        token = place.token(creator=creator)
        with place.client(token) as client:
            assert client.get("/api/v1/status").status_code == 200
        with place.client(token, changed) as client:
            assert client.get("/api/v1/status").status_code == 401
    # Somebody else has taken over the name.
    with place.client(place.token(creator=Creator("digger", 99))) as client:
        assert client.get("/api/v1/status").status_code == 401


def test_an_old_token_does_not_take_back_a_name(place: Place) -> None:
    """Somebody deletes the kept number, so that another account can use the name. @relation(REV-130, scope=function)"""
    control = Control(place.settings.control)
    control.is_listed(["digger"], 88, "digger")
    token = place.token(creator=Creator("digger", 88))
    (place.settings.control / "account-digger").unlink()
    with place.client(token) as client:
        assert client.get("/api/v1/status").status_code == 401
    assert control.is_listed(["digger"], 99, "digger")


def test_only_the_hash_is_kept(place: Place) -> None:
    """@relation(REV-130, scope=function)"""
    token = place.token()
    (file,) = (place.folder / "tokens").iterdir()
    assert token.split("_", 2)[2] not in file.read_text()
    file.write_text("{}")
    assert place.tokens.find(token) is None
    assert place.tokens.of(MOLE) == []


@pytest.mark.parametrize(("headers", "status"), [
    ({"Host": "evil.example.com"}, 403),
    ({"Host": "192.168.1.20:8082"}, 200),
    ({"Origin": "https://evil.example.com"}, 403),
    ({"Origin": "null"}, 403),
    ({"Origin": "http://api.lan"}, 200),
])
def test_no_foreign_web_pages(place: Place, headers: dict[str, str], status: int) -> None:
    """@relation(REV-131, scope=function)"""
    with place.client(place.token()) as client:
        answer = client.get("/api/v1/status", headers=headers)
        assert answer.status_code == status
        assert "Access-Control-Allow-Origin" not in answer.headers


def test_too_many_requests(place: Place) -> None:
    """@relation(REV-131, scope=function)"""
    with place.client(place.token()) as client:
        codes = [client.get("/nothing").status_code for _ in range(api.PER_MINUTE + 1)]
        assert codes == [404] * api.PER_MINUTE + [429]
        assert client.get("/api/v1/status", headers={"Authorization": f"Bearer {place.token()}"}).status_code == 200
        place.now += 61
        assert client.get("/api/v1/status").status_code == 200


def test_size_of_a_request(place: Place) -> None:
    """@relation(REV-131, scope=function)"""
    with place.client(place.token()) as client:
        assert client.post("/mcp", content=b"x" * (api.MAX_BODY + 1)).status_code == 413
        assert client.post("/mcp", content=iter([b"x"])).status_code == 411


def test_nothing_can_be_changed(place: Place) -> None:
    """@relation(REV-094, scope=function)"""
    place.review("a/b", 1)
    with place.client(place.token(security=True)) as client:
        for path in ("status", "repositories", "reviews", "reviews/1", "usage"):
            for method in ("POST", "PUT", "PATCH", "DELETE"):
                assert client.request(method, f"/api/v1/{path}").status_code in (404, 405)


def test_page_for_trying_out(place: Place, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-097, scope=function)"""
    monkeypatch.setattr(swagger, "FOLDER", tmp_path)
    with place.client() as client:
        assert client.get(api.DOCS).status_code == 401  # no files of Swagger UI, no page
    for name in ("swagger-ui.css", "swagger-ui-bundle.js"):
        (tmp_path / name).write_text(name)
    with place.client() as client:
        page = client.get(api.DOCS)
        assert "default-src 'none'" in page.headers["Content-Security-Policy"]
        addresses = re.findall(r'(?:src|href)="([^"]+)"', page.text)
        assert len(addresses) == 3 and not any("//" in address for address in addresses)
        for address in addresses:
            assert client.get(f"/api/v1/{address}").status_code == 200
        description = client.get(api.DESCRIPTION).json()
        assert description["info"]["version"] == "1"  # not that of ClawDigger, which would tell what holes are open
        assert {f"/api/v1/{path}" for path in ("status", "repositories", "reviews/{id}", "actions/{id}")} <= description["paths"].keys()
        assert client.get(api.DOCS, headers={"Host": "evil.example.com"}).status_code == 403
        assert client.post(api.DOCS).status_code == 401


# What a key gets to see ------------------------------------------------------


def test_status_repositories_and_usage(place: Place) -> None:
    """@relation(REV-094, scope=function)"""
    place.store.sign_of_life("poll", NOW - 20)
    place.review("a/b", 1)
    place.store.add_job("a/b", 2, "c", "t", "Waits", "", now=NOW, ready_at=NOW + 300)
    Control(place.settings.control).pause("a/Secret")
    with place.client(place.token()) as client:
        status = client.get("/api/v1/status").json()
        assert status["service_alive"] is True
        assert [limit["name"] for limit in status["limits"]] == ["5 hours", "week", "month"]
        assert status["limits"][0]["used_dollars"] > 0
        assert [(job["pull_request"], job["title"], job["state"]) for job in status["queue"]] == [(2, "Waits", "waiting")]
        first, second = client.get("/api/v1/repositories").json()
        assert (first["name"], first["active"], first["writes_on_github"], first["reviews"]) == ("a/b", True, True, 1)
        assert first["paused_since"] is None and second["paused_since"]
        usage = client.get("/api/v1/usage", params={"days": 2}).json()
        assert usage["models"][0]["input_tokens"] == 1000
        assert usage["dollars"] == usage["days"][0]["dollars"] > 0


def test_list_of_reviews_in_pages(place: Place) -> None:
    """@relation(REV-094, scope=function)"""
    jobs = [place.review("a/b", number).id for number in (1, 2, 1)]
    with place.client(place.token()) as client:
        def ask(**more: Any) -> tuple[list[int], int | None]:
            found = client.get("/api/v1/reviews", params=more).json()
            return [review["id"] for review in found["reviews"]], found["next_before"]

        assert ask(limit=2) == ([jobs[2], jobs[1]], jobs[1])
        assert ask(limit=2, before=jobs[1]) == ([jobs[0]], None)
        assert ask(repository="A/B", pull_request=1) == ([jobs[2], jobs[0]], None)
        assert ask(repository="a/secret") == ([], None)
        assert client.get("/api/v1/reviews", params={"repository": "x/y"}).status_code == 404
        assert client.get("/api/v1/reviews", params={"limit": 1000}).status_code == 422


def test_only_the_repositories_of_the_token(place: Place) -> None:
    """@relation(REV-095, scope=function)"""
    other = place.review("a/Secret", 1).id
    own = place.review("a/b", 1).id
    place.store.add_job("a/Secret", 2, "c", "t", "Waits", "", now=NOW, ready_at=NOW + 300)
    with place.client(place.token(security=True, repositories=("a/b",))) as client:
        assert client.get("/api/v1/status").json()["queue"] == []
        assert [found["name"] for found in client.get("/api/v1/repositories").json()] == ["a/b"]
        assert [found["id"] for found in client.get("/api/v1/reviews").json()["reviews"]] == [own]
        assert client.get("/api/v1/reviews", params={"repository": "a/Secret"}).status_code == 404
        missing, hidden = client.get("/api/v1/reviews/999"), client.get(f"/api/v1/reviews/{other}")
        assert (hidden.status_code, hidden.json()) == (404, missing.json())
        assert {cost["repository"] for cost in client.get("/api/v1/usage").json()["models"]} == {"a/b"}


def test_confidential_findings(place: Place) -> None:
    """Everywhere they can stand: findings, what was left out, messages, and the number of findings.

    @relation(REV-096, scope=function)
    """
    message = {"tool": "zizmor", "path": "w.yml", "line": 3, "rule": "template-injection", "text": "Oops"}
    harmless = {"tool": "ruff", "path": "a.py", "line": 1, "rule": "F401", "text": "unused import"}
    whole = place.review("a/b", 0, finding(title="Harmless", text="Wrong sum"), finding(**HOLE),
                         messages=(message, harmless), dropped=(finding(**HOLE),)).id
    with place.client(place.token()) as client:
        answer = client.get(f"/api/v1/reviews/{whole}")
        found = answer.json()
        assert "injection" not in answer.text and "Oops" not in answer.text
        assert [one["title"] for one in found["findings"]] == ["Harmless"]
        assert found["analysers"][0]["messages"] is None
        assert found["confidential_left_out"] is True
        assert found["web_page"] == f"https://digger.lan/jobs/{whole}"
        assert client.get("/api/v1/reviews").json()["reviews"][0]["findings"] is None
    with place.client(place.token(security=True)) as client:
        found = client.get(f"/api/v1/reviews/{whole}").json()
        assert [(one["title"], one["confidential"]) for one in found["findings"]] == [("Harmless", False), ("SQL injection", True)]
        assert len(found["dropped"]) == 1 and len(found["analysers"][0]["messages"]) == 2
        assert found["confidential_left_out"] is False
        assert client.get("/api/v1/reviews").json()["reviews"][0]["findings"] == 2


def test_findings_that_stand_on_github_are_not_held_back(place: Place) -> None:
    """@relation(REV-096, scope=function)"""
    written, quiet = place.review("a/b", 1, finding(**HOLE), written=True).id, place.review("a/Secret", 1, finding(**HOLE)).id
    with place.client(place.token()) as client:
        assert client.get(f"/api/v1/reviews/{written}").json()["findings"][0]["title"] == "SQL injection"
        found = client.get(f"/api/v1/reviews/{quiet}").json()
        assert (found["findings"], found["confidential_left_out"]) == ([], True)
        # It still stands there while the service writes it again, and if that fails.
        place.store.keep_verdict(place.store.job(written), "open", 1)
        for state in ("waiting", "failed"):
            place.store.finish_post(written, state)
            assert len(client.get(f"/api/v1/reviews/{written}").json()["findings"]) == 1


def test_a_whole_repository_is_held_back_also_with_its_issue(place: Place) -> None:
    """@relation(REV-096, scope=function)"""
    job = place.review("a/b", 0, finding(**HOLE), written=True, left_out=["big.c"]).id
    assert place.store.is_written(job)
    with place.client(place.token()) as client:
        found = client.get(f"/api/v1/reviews/{job}").json()
        assert (found["findings"], found["confidential_left_out"], found["files_left_out"]) == ([], True, ["big.c"])
        assert client.get("/api/v1/reviews").json()["reviews"][0]["findings"] is None


def test_what_does_not_stand_on_github_is_held_back(place: Place) -> None:
    """Of what was left out, only titles stand there, and of the messages only how many there are.

    @relation(REV-096, scope=function)
    """
    message = {"tool": "cppcheck", "path": "a.c", "line": 3, "rule": "arrayIndexOutOfBounds", "text": "Index 9 of 8"}
    job = place.review("a/b", 1, finding(), written=True, messages=(message,), dropped=(finding(**HOLE),)).id
    with place.client(place.token()) as client:
        answer = client.get(f"/api/v1/reviews/{job}")
        assert "injection" not in answer.text and "Index 9" not in answer.text
        assert (len(answer.json()["findings"]), answer.json()["confidential_left_out"]) == (1, True)


def test_usage_begins_at_midnight(place: Place) -> None:
    """As on the web page, so that the first day is a whole one. @relation(REV-094, scope=function)"""
    midnight = datetime.fromtimestamp(NOW).replace(hour=0, minute=0, second=0).timestamp()
    job = place.review("a/b", 1)
    for at in (midnight - DAY - 1, midnight - DAY + 1):
        place.store.spend(job, "claude-sonnet-5-6", Usage(input=1000, output=10), at)
    with place.client(place.token()) as client:
        usage = client.get("/api/v1/usage", params={"days": 2}).json()
        assert (len(usage["days"]), usage["models"][0]["calls"]) == (2, 2)


def test_review_without_a_result_and_odd_names(place: Place) -> None:
    """@relation(REV-094, scope=function)"""
    job = place.store.add_job("a/b", 5, "c", "t", "Waits", "", now=NOW, ready_at=NOW + 300)
    odd = place.review("a/b", 6, finding(path="b\udce4.py")).id
    with place.client(place.token()) as client:
        found = client.get(f"/api/v1/reviews/{job}").json()
        assert (found["state"], found["findings"], found["model"]) == ("waiting", [], None)
        assert client.get(f"/api/v1/reviews/{odd}").json()["findings"][0]["path"] == "b\\udce4.py"


def test_unreadable_database(place: Place) -> None:
    """@relation(REV-094, scope=function)"""
    place.store.close()
    (place.folder / "clawdigger.sqlite3").unlink()
    with place.client(place.token()) as client:
        assert client.get("/api/v1/status").status_code == 503


# MCP -------------------------------------------------------------------------


def _rpc(client: TestClient, method: str, **params: Any) -> Any:
    answer = client.post("/mcp", json={"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, headers={
        "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-11-25"})
    assert answer.status_code == 200
    return answer.json()["result"]


def _call(client: TestClient, tool: str, **arguments: Any) -> Any:
    return _rpc(client, "tools/call", name=tool, arguments=arguments)


def test_tools_say_the_same_as_the_api(place: Place) -> None:
    """@relation(REV-094, REV-131, scope=function)"""
    job = place.review("a/b", 1, finding()).id
    with place.client(place.token()) as client:
        tools = _rpc(client, "tools/list")["tools"]
        pairs = {"get_status": ("status", {}), "list_repositories": ("repositories", {}), "list_reviews": ("reviews", {}),
                 "get_review": (f"reviews/{job}", {"review_id": job}), "get_usage": ("usage", {})}
        assert {tool["name"] for tool in tools if tool["annotations"]["readOnlyHint"]} == {*pairs, "get_action"}
        for tool, (path, arguments) in pairs.items():
            answer = json.loads(_call(client, tool, **arguments)["content"][0]["text"])
            assert answer == {"note": api.NOTE, "data": client.get(f"/api/v1/{path}").json()}


@pytest.mark.parametrize(("tool", "path", "name", "wrong"), [
    ("get_review", "reviews/{}", "review_id", (0, 2**63)), ("list_reviews", "reviews?limit={}", "limit", (0, 101)),
    ("list_reviews", "reviews?before={}", "before", (0, 2**63)), ("get_usage", "usage?days={}", "days", (0, 367))])
def test_the_same_limits(place: Place, tool: str, path: str, name: str, wrong: tuple[int, int]) -> None:
    """@relation(REV-094, scope=function)"""
    with place.client(place.token()) as client:
        for value in wrong:
            assert client.get(f"/api/v1/{path.format(value)}").status_code == 422
            assert _call(client, tool, **{name: value})["isError"]


def test_tools_know_the_token(place: Place) -> None:
    """@relation(REV-095, REV-096, scope=function)"""
    whole = place.review("a/b", 0, finding(**HOLE)).id
    other = place.review("a/Secret", 1).id
    with place.client(place.token(repositories=("a/b",))) as client:
        answer = _call(client, "get_review", review_id=whole)
        assert "injection" not in json.dumps(answer) and '"confidential_left_out": true' in json.dumps(
            json.loads(answer["content"][0]["text"]))
        refused = _call(client, "get_review", review_id=other)
        assert refused["isError"] and "may not see it" in refused["content"][0]["text"]


# The page for the keys -------------------------------------------------------


class Browser:
    def __init__(self, place: Place, settings: Settings | None = None) -> None:
        self.server = Running(web_site.app(settings or place.settings, lambda: place.now))
        self.cookie = ""

    def ask(self, method: str, path: str, **fields: Any) -> tuple[int, str]:
        connection = http.client.HTTPConnection("127.0.0.1", self.server.port, timeout=10)
        headers = {"Host": "digger.lan", "Origin": "https://digger.lan", "Cookie": self.cookie}
        connection.request(method, path, urlencode(fields, doseq=True) or None, headers)
        answer = connection.getresponse()
        if cookie := answer.headers["Set-Cookie"]:
            self.cookie = cookie.split(";")[0]
        return answer.status, answer.read().decode()


@pytest.fixture
def browser(place: Place) -> Iterator[Browser]:
    browser = Browser(place)
    yield browser
    browser.server.close()


GOOD = {"action": "create", "budget": "0", "name": "x", "days": "1", "all": "on", "api": "read", "mcp": "none"}


def test_create_change_and_revoke_on_the_web_page(place: Place, browser: Browser, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-095, REV-098, REV-102, scope=function)"""
    caplog.set_level("INFO")
    assert browser.ask("POST", "/tokens", **GOOD)[0] == 303  # to the sign-in
    assert place.tokens.of(MOLE) == []
    browser.ask("POST", "/sign-in", name="mole", password=PASSWORD)
    assert '<a href="/tokens" aria-current="true">' in browser.ask("GET", "/tokens")[1]
    status, page = browser.ask("POST", "/tokens", action="create", name="<b>", days=30, repository="a/b", security="on",
                               api="read", mcp="none", budget="0")
    assert status == 200
    # web.js would fetch the page again, and the token would vanish.
    assert page.count("<script") == page.count('<script src="/copy.js" defer></script>') == 1
    assert '<h2>&lt;b&gt;</h2>' in page and re.search(r'<button type="button" class="copy"[^>]* hidden>Copy</button>', page)
    assert "clipboard" in browser.ask("GET", "/copy.js")[1]
    match = re.search(r"clawdigger_[0-9a-f]{16}_[\w-]{43}", page)
    assert match
    with place.client(match[0]) as client:
        assert [found["name"] for found in client.get("/api/v1/repositories").json()] == ["a/b"]
        assert client.post("/mcp").status_code == 403
        (token,) = place.tokens.of(MOLE)
        assert (token.creator, token.until, token.rights) == (MOLE, NOW + 30 * DAY, Rights(READ, NONE, True, ("a/b",)))
        page = browser.ask("GET", "/tokens")[1]
        assert "&lt;b&gt;" in page and match[0] not in page
        # The form shows what holds, and a change holds at once.
        address = f"/tokens/{token.id}"
        page = browser.ask("GET", address)[1]
        assert 'value="a/b" checked' in page and 'name="all" value="on">' in page and 'name="security" value="on" checked' in page
        assert '<select name="mcp"><option value="none" selected>' in page
        assert browser.ask("POST", address, action="change", name="new", all="on", api="none", mcp="write", budget="2.50")[0] == 303
        (changed,) = place.tokens.of(MOLE)
        assert (changed.name, changed.rights) == ("new", Rights(NONE, WRITE, False, None, 2.5))
        assert (changed.until, changed.hash) == (token.until, token.hash)
        assert client.get("/api/v1/status").status_code == 403
    assert browser.ask("POST", address, action="revoke")[0] == 303
    assert place.tokens.of(MOLE) == []
    assert browser.ask("POST", address, action="revoke")[0] == 404
    assert match[0] not in caplog.text


@pytest.mark.parametrize("change", [
    {"name": " "}, {"name": "x" * 61}, {"name": "a\nb"}, {"days": "0"}, {"days": "367"}, {"days": "x"}, {"all": []},
    {"all": [], "repository": ["a/b", "x/y"]}, {"api": "none"}, {"api": "root"}, {"mcp": []},
    {"budget": ""}, {"budget": "-1"}, {"budget": "1e9"}, {"budget": "10001"}, {"budget": "nan"}])
def test_wishes_that_are_refused(place: Place, browser: Browser, change: dict[str, Any]) -> None:
    """@relation(REV-095, scope=function)"""
    browser.ask("POST", "/sign-in", name="mole", password=PASSWORD)
    status, page = browser.ask("POST", "/tokens", **GOOD | change)
    assert (status, 'role="alert"' in page) == (400, True)
    assert "<script" not in page  # it would fetch the page without the message
    assert place.tokens.of(MOLE) == []
    if "days" not in change:
        place.token()
        (token,) = place.tokens.of(MOLE)
        assert browser.ask("POST", f"/tokens/{token.id}", **GOOD | change | {"action": "change"})[0] == 400
        assert place.tokens.of(MOLE) == [token]


def test_everybody_manages_only_their_own_tokens(place: Place, browser: Browser) -> None:
    """@relation(REV-098, scope=function)"""
    browser.ask("POST", "/sign-in", name="mole", password=PASSWORD)
    # The same name, but an account of GitHub.
    other, _ = place.tokens.create("theirs", Rights(READ, READ, False, None), Creator("mole", 77), NOW, NOW + DAY)
    assert "theirs" not in browser.ask("GET", "/tokens")[1]
    assert browser.ask("GET", f"/tokens/{other.id}")[0] == 404
    for form in ({"action": "revoke"}, GOOD | {"action": "change"}):
        assert browser.ask("POST", f"/tokens/{other.id}", **form)[0] == 404
    assert place.tokens.of(Creator("renamed", 77)) == [other]


def test_api_and_mcp_server_apart(place: Place) -> None:
    """@relation(REV-098, scope=function)"""
    for api_level, mcp_level, for_api, for_mcp in ((READ, NONE, 200, 403), (NONE, WRITE, 403, 200), (WRITE, READ, 200, 200)):
        with place.client(place.token(api_level, mcp_level)) as client:
            assert client.get("/api/v1/status").status_code == for_api
            answer = client.post("/mcp", json={"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": {}}, headers={
                "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-11-25"})
            assert answer.status_code == for_mcp


def test_no_tokens_without_a_sign_in(place: Place) -> None:
    """@relation(REV-095, scope=function)"""
    settings = installation("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\nweb: {names: [digger.lan]}\n"
                            f"data: {place.folder}\ncontrol: {place.folder / 'control'}\ntokens: {place.folder / 'tokens'}\n")
    browser = Browser(place, settings)
    try:
        assert "only access tokens if" in browser.ask("GET", "/tokens")[1]
        assert browser.ask("POST", "/tokens", **GOOD)[0] == 400
        (place.folder / "tokens").rmdir()
        assert browser.ask("GET", "/tokens")[0] == 404
        assert 'href="/tokens"' not in browser.ask("GET", "/")[1]
    finally:
        browser.server.close()


def test_compose_lets_the_api_only_ask() -> None:
    """@relation(REV-130, REV-132, scope=function)"""
    compose = yaml.safe_load((Path(__file__).parent.parent / "deploy" / "compose.yml").read_text(encoding="utf-8"))
    service = compose["services"]["api"]
    assert service["profiles"] == ["api"]
    assert service["ports"][0].startswith("${CLAWDIGGER_API_ADDRESS:-127.0.0.1}:")
    assert [mount for mount in service["volumes"] if not mount.endswith(":ro")] == ["actions:/actions"]
    assert not [mount for mount in service["volumes"] if "secrets" in mount]
    assert "tokens:/tokens" in compose["services"]["web"]["volumes"]
    assert {"actions:/actions", "tokens:/tokens:ro"} <= set(compose["services"]["service"]["volumes"])


def test_unusable_database_is_only_explained_in_the_log(place: Place, browser: Browser, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-094, scope=function)"""
    place.store.close()
    for file in place.settings.data.glob("clawdigger.sqlite3*"):
        file.unlink()
    browser.ask("POST", "/sign-in", name="mole", password=PASSWORD)
    with place.client(place.token()) as client:
        answers = client.get("/api/v1/status"), browser.ask("GET", "/")
    assert answers[0].status_code == answers[1][0] == 503
    for text in (answers[0].text, answers[1][1]):
        assert "See the log." in text and "sqlite" not in text
    assert caplog.text.count("cannot read the database") == 2
