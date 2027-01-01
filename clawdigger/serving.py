"""How the web page and the API listen: the settings of uvicorn that both need.

@relation(REV-040, REV-094, scope=file)
"""

from __future__ import annotations

import asyncio
from typing import Any

import uvicorn
from starlette.types import ASGIApp
from uvicorn.protocols.http.h11_impl import H11Protocol

PATIENCE = 20  # seconds until a connection has sent the head of a request


class _Impatient(H11Protocol):
    """Ends connections that do not finish the head of a request, which uvicorn itself waits for without an end.

    Otherwise, a few of them would use up ``limit_concurrency``, and nobody else would get an answer.
    """

    _waiting: asyncio.TimerHandle | None = None

    def connection_made(self, transport: asyncio.Transport) -> None:  # type: ignore[override]
        super().connection_made(transport)
        self._waiting = self.loop.call_later(PATIENCE, self._give_up)

    def data_received(self, data: bytes) -> None:
        super().data_received(data)
        if self._is_answering():
            self._stop_waiting()
        elif self._waiting is None:  # further data does not extend the time
            self._waiting = self.loop.call_later(PATIENCE, self._give_up)

    def connection_lost(self, exc: Exception | None) -> None:
        self._stop_waiting()
        super().connection_lost(exc)

    def _is_answering(self) -> bool:
        return self.cycle is not None and not self.cycle.response_complete

    def _stop_waiting(self) -> None:
        if self._waiting is not None:
            self._waiting.cancel()
            self._waiting = None

    def _give_up(self) -> None:
        self._waiting = None
        if not self._is_answering():
            self.transport.close()


def configuration(app: ASGIApp, address: str, port: int, **more: Any) -> uvicorn.Config:
    # The own settings for the log stay. A line for every request would only fill it.
    return uvicorn.Config(app, host=address, port=port, http=_Impatient, log_config=None, access_log=False,
                          server_header=False, proxy_headers=False, **more)


def serve(app: ASGIApp, address: str, port: int, most: int, patience: int) -> None:
    """``most``: connections at the same time. ``patience``: seconds for open answers when this process ends."""
    uvicorn.Server(configuration(app, address, port, limit_concurrency=most, timeout_graceful_shutdown=patience)).run()
