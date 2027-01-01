"""Webhooks: what the receiver accepts, and when the service looks at GitHub."""

from __future__ import annotations

import http.client
import json
import socket
import sqlite3
import threading
import time
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import pytest
import yaml
from test_review import finding
from test_service import NONE, World, decision

from clawdigger import webhook
from clawdigger.logs import in_one_line
from clawdigger.platform import PlatformError, Pull
from clawdigger.service import WEBHOOKS_TRUSTED
from clawdigger.settings import SettingsError, installation
from clawdigger.wake import Wake

SECRET = "s" * 32
DEPLOY = Path(__file__).parent.parent / "deploy"


def event(action: str = "opened", name: str = "a/b", **more: Any) -> dict[str, Any]:
    return {"action": action, "repository": {"full_name": name}, "sender": {"type": "User"}} | more


COMMENT = event("created", issue={"pull_request": {"url": "x"}})


class Receiver:
    def __init__(self, folder: Path) -> None:
        self.folder = folder
        self.settings = installation("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/B, a/c]\n"
                                     f"wake: {folder}\n")
        self.server = webhook.server(self.settings, SECRET, ("127.0.0.1", 0))
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def send(self, data: Any, name: str = "pull_request", method: str = "POST", path: str = "/webhook",
             secret: str = SECRET, **headers: str) -> int:
        body = data if isinstance(data, bytes) else json.dumps(data).encode()
        signature = "sha256=" + webhook.hmac.new(secret.encode(), body, "sha256").hexdigest()
        connection = http.client.HTTPConnection("127.0.0.1", self.server.server_port, timeout=10)
        sent = {"X-GitHub-Event": name, "X-Hub-Signature-256": signature} | {
            key.replace("_", "-"): value for key, value in headers.items()}
        connection.request(method, path, body, sent)
        return connection.getresponse().status

    def named(self) -> list[str]:
        return [name for name in self.settings.repositories if Wake(self.folder).take(name)]


@pytest.fixture
def receiver(tmp_path: Path) -> Iterator[Receiver]:
    found = Receiver(tmp_path)
    yield found
    found.server.shutdown()
    found.server.server_close()


def test_signature_of_the_documentation() -> None:
    """@relation(REV-019, scope=function)"""
    signature = "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
    assert webhook.is_signed(b"It's a Secret to Everybody", b"Hello, World!", signature)
    assert not webhook.is_signed(b"It's a Secret to Everybody", b"Hello, World?", signature)


def test_signed_webhook_names_its_repository(receiver: Receiver) -> None:
    """@relation(REV-002, REV-123, scope=function)"""
    assert receiver.send(event(name="A/b")) == 202  # GitHub may write the name in another way than the settings
    assert receiver.send(event(name="A/b")) == 202
    assert receiver.named() == ["a/B"]
    assert receiver.named() == []


def test_unsigned_requests_have_no_effect(receiver: Receiver) -> None:
    """@relation(REV-019, scope=function)"""
    assert receiver.send(event(), secret="x" * 32) == 401
    assert receiver.send(event(), X_Hub_Signature_256="") == 401
    assert receiver.send(event(), X_Hub_Signature_256="sha256=ü") == 401
    assert receiver.send(event(), path="/") == 404
    assert receiver.send(event(), path="/webhook?x=1") == 404
    assert receiver.send(event(), method="GET") == 501
    assert receiver.send(event(), Content_Length=str(webhook.MAX_BODY + 1)) == 413
    assert receiver.send(event(), Content_Length="-1") == 411
    assert receiver.named() == []


@pytest.mark.parametrize(("name", "data", "looks"), [
    ("pull_request", event("synchronize"), True),
    ("pull_request", event("labeled"), False),
    ("pull_request_review_thread", event("resolved"), True),
    ("issue_comment", COMMENT, True),
    ("issue_comment", COMMENT | {"action": "edited"}, False),
    ("issue_comment", COMMENT | {"sender": {"type": "Bot"}}, False),
    ("issue_comment", COMMENT | {"issue": {}}, False),
    ("ping", {"zen": "x"}, False),
    ("pull_request", event(name="other/repo/x"), False),
    ("pull_request", event(name="-" * 200_000), False),
    ("pull_request", event(repository=None), False),
    ("pull_request", event(repository={"full_name": 1}), False),
    ("pull_request", event(action=["opened"]), False),  # type: ignore[arg-type]
    ("pull_request", [], False),
    ("pull_request", b"\xff", False),
    ("pull_request", b"[" * 200_000, False),
])
def test_only_what_matters_starts_a_look(receiver: Receiver, name: str, data: Any, looks: bool) -> None:
    """@relation(REV-002, scope=function)"""
    assert receiver.send(data, name) == (202 if looks else 200)
    assert receiver.named() == (["a/B"] if looks else [])


def test_other_repositories_are_left_to_the_service(receiver: Receiver) -> None:
    """They may be active because of the web page, which the receiver cannot know. @relation(REV-086, scope=function)"""
    assert receiver.send(event(name="other/repo")) == 202
    assert Wake(receiver.folder).take("other/repo")


@pytest.mark.parametrize("line_break", ["\n", "\r", "\r\n"])
def test_name_cannot_forge_a_line_of_the_log(receiver: Receiver, caplog: pytest.LogCaptureFixture,
                                             line_break: str) -> None:
    with caplog.at_level("INFO"):
        assert receiver.send(event(name=f"a/b{line_break}INFO forged")) == 200
        assert receiver.send(event(name=f"a/b{line_break}")) == 200
    assert not caplog.records
    assert len(in_one_line(f"a/b{line_break}INFO forged").splitlines()) == 1


def test_github_hears_that_nothing_was_noted(receiver: Receiver) -> None:
    """@relation(REV-123, scope=function)"""
    receiver.folder.rmdir()
    assert receiver.send(event()) == 500
    receiver.folder.mkdir()


def test_short_secret_is_refused(receiver: Receiver) -> None:
    """@relation(REV-019, scope=function)"""
    with pytest.raises(SettingsError, match="32 characters"):
        webhook.server(receiver.settings, "", ("127.0.0.1", 0))


class Woken(World):
    """Counts how often GitHub is asked."""

    def __init__(self, folder: Path) -> None:
        (folder / "wake").mkdir()
        super().__init__(folder, f"wake: {folder / 'wake'}\n")
        self.mailbox = Wake(folder / "wake")
        self.looks = 0
        ask = self.github.open_pulls

        def open_pulls(repository: str) -> list[Pull]:
            self.looks += 1
            return ask(repository)

        self.github.open_pulls = open_pulls  # type: ignore[method-assign]

    def minutes(self, count: int) -> int:
        """Gives the number of looks in this time."""
        before = self.looks
        for _ in range(count):
            self.now += 60
            self.service.poll()
        return self.looks - before


@pytest.fixture
def woken(tmp_path: Path) -> Woken:
    return Woken(tmp_path)


def test_webhook_starts_a_look_at_once(woken: Woken) -> None:
    """@relation(REV-002, scope=function)"""
    woken.push(1, {"b.py": "a = 1\n"})
    woken.service.wake()
    assert woken.states() == []
    woken.mailbox.name("a/b")
    woken.service.wake()
    assert woken.states() == [(1, "waiting")]
    woken.mailbox.name("a/b")  # the same once more
    woken.service.wake()
    woken.service.wake()
    assert (woken.states(), woken.looks) == ([(1, "waiting")], 2)


def test_service_looks_less_often_only_while_webhooks_arrive(woken: Woken) -> None:
    """@relation(REV-123, scope=function)"""
    assert woken.minutes(20) == 20
    woken.mailbox.name("a/b")
    woken.service.wake()
    assert woken.minutes(1) == 1  # once more, in case the lists of GitHub were too old
    assert woken.minutes(20) == 2
    woken.now += WEBHOOKS_TRUSTED
    assert woken.minutes(20) == 20



def test_what_no_webhook_tells_keeps_the_usual_pace(woken: Woken) -> None:
    """@relation(REV-123, scope=function)"""
    woken.mailbox.name("a/b")
    woken.service.wake()
    woken.minutes(1)
    control = woken.settings.control
    control.mkdir()
    (control / "pause-a%2Fb").touch()
    assert woken.minutes(10) == 10  # the end of a pause
    (control / "pause-a%2Fb").unlink()
    woken.minutes(1)
    assert woken.minutes(9) == 0

    woken.push(1, {"b.py": "a = 1\n"})
    woken.mailbox.name("a/b")
    woken.service.wake()
    woken.now += 600
    job = woken.store.next_job(woken.now)
    assert job is not None
    woken.store.begin(job, "claude-sonnet-5-6", 1.0, None)
    woken.push(1, {"b.py": "a = 2\n"})
    woken.minutes(1)
    assert woken.minutes(5) == 5  # the push during a review


def test_failed_look_is_repeated_soon(woken: Woken) -> None:
    """@relation(REV-123, scope=function)"""
    woken.mailbox.name("a/b")
    woken.service.wake()
    woken.minutes(1)
    ask = woken.github.open_pulls

    def fails(_repository: str) -> list[Pull]:
        raise PlatformError("down", 502)

    woken.github.open_pulls = fails  # type: ignore[method-assign]
    woken.mailbox.name("a/b")
    woken.service.wake()
    woken.github.open_pulls = ask  # type: ignore[method-assign]
    assert woken.minutes(1) == 1


def test_failure_between_two_looks(woken: Woken, monkeypatch: pytest.MonkeyPatch) -> None:
    """Between them only the checks follow. A failure there also brings back the usual pace for one look.

    @relation(REV-123, scope=function)
    """
    woken.mailbox.name("a/b")
    woken.service.wake()
    woken.minutes(1)
    assert woken.minutes(2) == 0

    def fails(_repository: str) -> None:
        raise PlatformError("down", 502)

    with monkeypatch.context() as patch:
        patch.setattr(woken.service, "_show_checks", fails)
        patch.setattr(woken.service._repositories, "publishes", lambda _repository: True)
        assert woken.minutes(1) == 0
    assert woken.minutes(1) == 1


def test_unexpected_failure_after_a_webhook(woken: Woken, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-123, scope=function)"""
    woken.mailbox.name("a/b")
    woken.service.wake()
    woken.minutes(1)

    def locked(*_args: object) -> None:
        raise sqlite3.OperationalError("database is locked")

    woken.mailbox.name("a/b")
    with monkeypatch.context() as patch:
        patch.setattr(woken.service, "_poll", locked)
        with pytest.raises(sqlite3.OperationalError):
            woken.service.wake()
    assert woken.minutes(1) == 1


def test_only_a_few_bodies_at_once(receiver: Receiver, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-123, scope=function)"""
    monkeypatch.setattr(webhook, "_PATIENCE", 0.2)
    slow = []
    for _ in range(webhook._PARALLEL):
        slow.append(socket.create_connection(("127.0.0.1", receiver.server.server_port)))
        slow[-1].sendall(b"POST /webhook HTTP/1.1\r\nContent-Length: 9\r\nX-Hub-Signature-256: x\r\n\r\n")
    time.sleep(0.3)
    assert receiver.send(event()) == 503
    for connection in slow:
        connection.close()
    time.sleep(0.3)
    assert receiver.send(event()) == 202


def test_review_after_a_webhook(woken: Woken) -> None:
    """@relation(REV-002, REV-022, scope=function)"""
    woken.push(1, {"b.py": "a = 1\n"})
    woken.mailbox.name("a/b")
    woken.service.wake()
    woken.answers = [{"findings": [finding()]}, NONE, NONE, {"decisions": [decision(1, "keep")]}]
    woken.now += 360
    while woken.service.work():
        pass
    woken.mailbox.name("a/b")  # a late copy
    woken.service.wake()
    assert woken.states() == [(1, "done")]


def test_note_that_stays_does_not_start_looks(woken: Woken, monkeypatch: pytest.MonkeyPatch,
                                              caplog: pytest.LogCaptureFixture) -> None:
    """@relation(REV-123, scope=function)"""
    def refuse(*_args: object, **_more: object) -> None:
        raise PermissionError("read-only")

    woken.mailbox.name("a/b")
    monkeypatch.setattr(Path, "unlink", refuse)
    woken.service.wake()
    woken.service.wake()
    assert woken.looks == 0
    assert caplog.text.count("webhooks have no effect") == 1


def test_compose_gives_the_receiver_only_its_secret() -> None:
    """@relation(REV-019, REV-123, scope=function)"""
    compose = yaml.safe_load((DEPLOY / "compose.yml").read_text(encoding="utf-8"))
    receiver = compose["services"]["webhook"]
    assert receiver["profiles"] == ["webhook"]
    assert receiver["ports"][0].startswith("${CLAWDIGGER_WEBHOOK_ADDRESS:-127.0.0.1}:")
    assert receiver["networks"] == ["webhook"]
    others = [other for name, other in compose["services"].items() if name != "webhook"]
    assert not any("webhook" in other.get("networks", []) for other in others)
    mounts = [mount["source"] if isinstance(mount, dict) else mount for mount in receiver["volumes"]]
    assert mounts == ["wake:/wake", "./clawdigger.yml:/etc/clawdigger/clawdigger.yml:ro", "./secrets/webhook-secret"]
    assert "wake:/wake" in compose["services"]["service"]["volumes"]


def test_template_for_the_proxy_fits_to_the_receiver() -> None:
    """@relation(REV-123, scope=function)"""
    text = (DEPLOY / "nginx-proxy-manager.conf").read_text(encoding="utf-8")
    assert f"location = {webhook.PATH} {{" in text
    assert f"client_max_body_size {webhook.MAX_BODY // 1024 ** 2}m;" in text
    assert "\nlocation / {" in text  # only at the beginning of a line Nginx Proxy Manager drops its own
