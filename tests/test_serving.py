"""@relation(REV-040, REV-094, scope=file)"""

from __future__ import annotations

import socket
import time
from collections.abc import Iterator

import pytest
from running import Running
from starlette.responses import PlainTextResponse
from starlette.types import Receive, Scope, Send

from clawdigger import serving

WHOLE = b"GET / HTTP/1.1\r\nHost: x\r\n\r\n"


async def _app(scope: Scope, receive: Receive, send: Send) -> None:
    if scope["type"] == "http":
        await PlainTextResponse("yes")(scope, receive, send)


def _ask(connection: socket.socket) -> None:
    connection.sendall(WHOLE)
    answer = b""
    while not answer.endswith(b"yes"):  # head and content can arrive apart
        part = connection.recv(1000)
        assert part
        answer += part


@pytest.fixture
def connection(monkeypatch: pytest.MonkeyPatch) -> Iterator[socket.socket]:
    monkeypatch.setattr(serving, "PATIENCE", 0.5)
    server = Running(_app)
    with socket.create_connection(("127.0.0.1", server.port), timeout=3) as found:
        yield found
    server.close()


def test_connections_without_a_request_end(connection: socket.socket) -> None:
    assert connection.recv(100) == b""


def test_drops_of_a_request_do_not_extend_the_time(connection: socket.socket) -> None:
    _ask(connection)
    begin = time.monotonic()
    with pytest.raises(OSError):  # the other side has closed
        while time.monotonic() - begin < 3:
            connection.sendall(b"G" if time.monotonic() - begin < 0.1 else b"E")
            time.sleep(0.1)
    assert time.monotonic() - begin < 2


def test_a_connection_can_ask_again(connection: socket.socket) -> None:
    for _ in range(4):
        _ask(connection)
        time.sleep(0.2)
