"""Signing in to the web page, with a password and with an invented GitHub."""

from __future__ import annotations

import base64
import getpass
import hashlib
import http.client
from collections.abc import Iterator
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlencode, urlsplit

import pytest
from running import Running

from clawdigger import cli, signin
from clawdigger import site as web_site
from clawdigger.access import Creator, Tokens
from clawdigger.platform import PlatformError
from clawdigger.settings import SettingsError, installation
from clawdigger.store import Store

PASSWORD = "correct horse & battery"
HASH = signin.hash_of(PASSWORD)
ADDRESS = "https://digger.example.com"
BASE = "github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\n"
GITHUB = "github: {client_id: Iv1, client_secret_file: %s, accounts: [77]}"
BY_PASSWORD = f"password: {{name: mole, hash: '{HASH}'}}"


class Site:
    def __init__(self, folder: Path, ways: str) -> None:
        self.now = 1_800_000_000.0
        self.account: Any = {"id": 77, "login": "the-mole"}
        self.token: Any = {"access_token": "ghu_x"}
        self.asked: list[tuple[str, str, dict[str, str], bytes | None]] = []
        (folder / "control").mkdir()
        (folder / "secret").write_text("very-secret\n")
        Store(folder / "clawdigger.sqlite3").close()
        self.control = folder / "control"
        settings = installation(f"{BASE}data: {folder}\ncontrol: {self.control}\ntokens: {folder}\n"
                                f"web: {{address: '{ADDRESS}', sign_in: {{{ways.replace('%s', str(folder / 'secret'))}}}}}\n")
        self.server = Running(web_site.app(settings, lambda: self.now, self._github))

    def _github(self, method: str, address: str, headers: dict[str, str], body: bytes | None) -> Any:
        self.asked.append((method, address, headers, body))
        answer = self.token if "access_token" in address else self.account
        if isinstance(answer, Exception):
            raise answer
        return answer

    def ask(self, method: str, path: str, body: str = "", cookie: str = "", scheme: str = "https") -> tuple[int, str]:
        connection = http.client.HTTPConnection("127.0.0.1", self.server.port, timeout=10)
        headers = {"Host": "digger.example.com", "Origin": f"{scheme}://digger.example.com", "Cookie": f"x=1; {cookie}"}
        connection.request(method, path, body or None, headers)
        answer = connection.getresponse()
        self.location, self.cookie = answer.headers["Location"], answer.headers["Set-Cookie"] or ""
        return answer.status, answer.read().decode()

    def by_password(self, name: str = "mole", password: str = PASSWORD, scheme: str = "https") -> tuple[int, str]:
        return self.ask("POST", "/sign-in", urlencode({"name": name, "password": password}), scheme=scheme)

    def at_github(self) -> tuple[dict[str, str], str]:
        """What GitHub is asked, and the cookie of the browser."""
        assert self.ask("GET", "/sign-in/github")[0] == 303
        return {key: value[0] for key, value in parse_qs(urlsplit(self.location).query).items()}, self.cookie.split(";")[0]

    def back(self, state: str, cookie: str, code: str = "c0de") -> tuple[int, str]:
        return self.ask("GET", f"{signin.CALLBACK}?{urlencode({'code': code, 'state': state})}", cookie=cookie)


@pytest.fixture
def site(tmp_path: Path) -> Iterator[Site]:
    site = Site(tmp_path, f"{GITHUB}, {BY_PASSWORD}")
    yield site
    site.server.close()


def test_nothing_without_sign_in(site: Site) -> None:
    """@relation(REV-050, REV-057, scope=function)"""
    for path in ("/", "/repositories", "/repositories/a/b", "/consumption", "/jobs/1", "/events", "/x"):
        for cookie in ("", f"{signin.SESSION}=", f"{signin.SESSION}=wrong"):
            status, page = site.ask("GET", path, cookie=cookie)
            assert (status, site.location, page) == (303, "/sign-in", "")
    assert site.ask("POST", "/repositories/a/b", "action=pause")[0] == 303
    assert list(site.control.iterdir()) == []
    status, page = site.ask("GET", "/sign-in")
    assert status == 200
    assert f'href="{ADDRESS}/sign-in/github"' in page
    assert 'type="password"' in page
    assert "/repositories" not in page
    assert page.index('type="password"') < page.index("/sign-in/github") < page.rindex("<svg")
    assert site.ask("GET", "/web.css")[0] == 200
    connection = http.client.HTTPConnection("127.0.0.1", site.server.port, timeout=10)
    connection.request("GET", "/logo.png", headers={"Host": "digger.example.com"})
    logo = connection.getresponse()
    assert (logo.headers["Content-Type"], logo.read(4)) == ("image/png", b"\x89PNG")


def test_password_and_sign_out(site: Site, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-057, scope=function)"""
    caplog.set_level("INFO")
    assert site.by_password()[0] == 303
    assert site.location == "/"
    assert site.cookie.endswith("; HttpOnly; SameSite=Lax; Secure")
    session = site.cookie.split(";")[0]
    status, page = site.ask("GET", "/", cookie=session)
    assert status == 200
    assert 'action="/sign-out"><span class="quiet">mole</span>' in page
    assert site.ask("GET", "/sign-in", cookie=session)[0] == 303
    assert site.ask("POST", "/repositories/a/b", "action=pause", session)[0] == 303
    assert len(list(site.control.iterdir())) == 1
    assert "a/b: pause by mole" in caplog.text
    assert PASSWORD not in caplog.text
    assert site.ask("POST", "/sign-out", cookie=session)[0] == 303
    assert site.ask("GET", "/", cookie=session)[0] == 303


def test_session_ends_and_cookie_without_encryption(site: Site) -> None:
    """@relation(REV-124, scope=function)"""
    site.by_password(scheme="http")
    assert "Secure" not in site.cookie
    session = site.cookie.split(";")[0]
    site.now += signin.LIFETIME - 1
    assert site.ask("GET", "/", cookie=session)[0] == 200
    site.now += 1
    assert site.ask("GET", "/", cookie=session)[0] == 303


def test_wrong_passwords_are_slowed_down(site: Site) -> None:
    """@relation(REV-124, scope=function)"""
    for name, password in (("mole", "x"), ("x", PASSWORD), ("", ""), ("mole", PASSWORD + " "), ("Mole", PASSWORD)):
        status, page = site.by_password(name, password)
        assert (status, site.cookie) == (403, "")
        assert "The name or the password is wrong." in page
    status, page = site.by_password()
    assert (status, site.cookie) == (403, "")
    assert "Wait 30 seconds" in page
    site.now += signin.PAUSE
    assert site.by_password()[0] == 303
    assert site.by_password("mole", "x")[0] == 403
    assert site.by_password()[0] == 303


def test_github(site: Site) -> None:
    """@relation(REV-057, scope=function)"""
    question, cookie = site.at_github()
    assert site.location.startswith("https://github.com/login/oauth/authorize?")
    assert question["redirect_uri"] == ADDRESS + signin.CALLBACK
    assert site.back(question["state"], cookie)[0] == 303
    assert site.location == "/"
    session = site.cookie.split(";")[0]
    assert "the-mole</span>" in site.ask("GET", "/", cookie=session)[1]
    (_, _, _, body), (_, address, headers, _) = site.asked
    assert body
    sent = {key: value[0] for key, value in parse_qs(body.decode()).items()}
    verifier = base64.urlsafe_b64encode(hashlib.sha256(sent["code_verifier"].encode()).digest()).decode().rstrip("=")
    assert (sent["client_secret"], sent["code"], verifier) == ("very-secret", "c0de", question["code_challenge"])
    assert (address, headers["Authorization"]) == ("https://api.github.com/user", "Bearer ghu_x")
    # An access token remembers the number of the account, because somebody else can take over the name.
    form = "action=create&name=x&days=1&all=on&api=read&mcp=none&budget=0"
    assert site.ask("POST", "/tokens", form, cookie=session)[0] == 200
    (token,) = Tokens(site.control.parent).of(Creator("new-name", 77))
    assert token.creator == Creator("the-mole", 77)


def test_only_the_accounts_in_the_settings(site: Site, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-124, scope=function)"""
    for account in ({"id": 78, "login": "<b>"}, {"id": "77", "login": "x"}, {"login": "x"}, [], PlatformError("down")):
        site.account = account
        question, cookie = site.at_github()
        status, page = site.back(question["state"], cookie)
        assert (status, site.cookie, "<b>" in page) == (403, "", False)
    site.account = {"id": 78, "login": "x\nroot has signed in"}
    question, cookie = site.at_github()
    site.back(question["state"], cookie)
    assert "GitHub account x root has signed in (78)" in caplog.text
    site.account = {"id": 78, "login": "<b>"}
    question, cookie = site.at_github()
    assert "The GitHub account &lt;b&gt; may not sign in here. Its number is 78." in site.back(question["state"], cookie)[1]


def test_answers_that_do_not_belong_to_this_browser(site: Site) -> None:
    """@relation(REV-050, REV-057, scope=function)"""
    question, cookie = site.at_github()
    other, _ = site.at_github()
    for state, sent in ((other["state"], cookie), (question["state"], ""), ("", f"{signin.STARTED}=."),
                        ("", ""), ("\u00e9", cookie)):
        status, page = site.back(state, sent)
        assert (status, site.cookie) == (403, "")
        assert "has expired" in page
    assert site.back(question["state"], cookie, code="")[0] == 403
    assert site.asked == []
    site.token = {"error": "bad_verification_code"}
    assert site.back(question["state"], cookie)[0] == 403
    assert len(site.asked) == 1


def test_accounts_by_name(tmp_path: Path, caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-058, REV-125, scope=function)"""
    site = Site(tmp_path, GITHUB.replace("[77]", "[The-Mole, 5]"))

    def status(number: int, login: str) -> int:
        site.account = {"id": number, "login": login}
        question, cookie = site.at_github()
        return site.back(question["state"], cookie)[0]

    assert status(78, "mole") == 403
    assert (status(77, "the-mole"), status(77, "THE-MOLE"), status(5, "x")) == (303, 303, 303)
    assert status(78, "the-mole") == 403  # somebody else has taken the name
    assert "belonged to account 77 and now belongs to account 78" in caplog.text
    (site.control / "account-the-mole").unlink()
    site.control.rmdir()
    assert status(77, "the-mole") == 403  # better nobody than anybody
    assert "Take over compose.yml once more" in caplog.text
    site.server.close()


def test_only_password(tmp_path: Path) -> None:
    """@relation(REV-057, scope=function)"""
    site = Site(tmp_path, BY_PASSWORD)
    assert "/sign-in/github" not in site.ask("GET", "/sign-in")[1]
    assert site.ask("GET", "/sign-in/github")[0] == 303
    assert site.location == "/sign-in"
    site.server.close()


@pytest.mark.parametrize(("block", "text"), [
    ("sign_in: {}", "needs github, password or both"),
    ("sign_in:", "expected settings"),
    ("sign_in: {github: {client_id: a, client_secret_file: /s, accounts: [1]}}", "needs web.address"),
    ("sign_in: {github: {client_id: a, client_secret_file: /s, accounts: []}}", "must not be empty"),
    ("sign_in: {github: {client_id: a, client_secret_file: /s}}", "missing: accounts"),
    ("sign_in: {password: {name: mole}}", "missing: hash"),
    ("sign_in: {password: {hash: hunter2}}", "clawdigger password"),
    ("address: https://a.example/", "without a path"),
])
def test_settings_that_are_refused(block: str, text: str) -> None:
    """@relation(REV-124, scope=function)"""
    with pytest.raises(SettingsError, match=text):
        installation(f"{BASE}web: {{{block}}}\n")


def test_hash_is_not_shown_and_command(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    """@relation(REV-124, scope=function)"""
    assert HASH not in repr(installation(f"{BASE}web: {{sign_in: {{{BY_PASSWORD}}}}}\n"))
    monkeypatch.setattr(getpass, "getpass", lambda _: PASSWORD)
    assert cli.main(["password"]) == 0
    printed = capsys.readouterr().out.strip()
    installation(f"{BASE}web: {{sign_in: {{password: {{hash: '{printed}'}}}}}}\n")
    monkeypatch.setattr(getpass, "getpass", lambda _: "too short")
    assert cli.main(["password"]) == 2


def test_events_end_with_the_session(site: Site, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-057, REV-092, scope=function)"""
    monkeypatch.setattr(web_site, "LOOK", 0.02)
    site.by_password()
    session = site.cookie.split(";")[0]
    connection = http.client.HTTPConnection("127.0.0.1", site.server.port, timeout=5)
    connection.request("GET", "/events", headers={"Host": "digger.example.com", "Cookie": session})
    answer = connection.getresponse()
    assert answer.readline() == b"data: changed\n"
    assert site.ask("POST", "/sign-out", cookie=session)[0] == 303
    assert b"data" not in answer.read().replace(b"data: changed", b"", 1)  # comes to an end
