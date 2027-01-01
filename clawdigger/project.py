"""What the web page shows about the project ClawDigger itself: links, stars and the newest version."""

from __future__ import annotations

import logging
import re
import threading
import time
from collections.abc import Callable
from typing import Any

from clawdigger.github import API_VERSION, Send, send
from clawdigger.platform import PlatformError

log = logging.getLogger("clawdigger")

NAME = "the78mole/ClawDiggerTunnelVision"
REPOSITORY = f"https://github.com/{NAME}"
PAGES = "https://the78mole.github.io/ClawDiggerTunnelVision/"
SPONSOR = "https://github.com/sponsors/the78mole"

AGE = 6 * 3600  # seconds until the number of stars is asked for again, also after an error
RELEASE_AGE = 3600  # the same for the newest release
#: Version of a build that did not come from the workflow (tools/package_version.py).
_OWN_BUILD = "0.0.0"
_VERSION = re.compile(r"[0-9]{1,6}(\.[0-9]{1,6}){2}")


class _Known[T]:
    """Something that GitHub knows about the project. The page never waits for it, and without an answer it is ``None``.

    The web page asks, not the browser, so no visitor is known to anybody else.

    @relation(REV-126, scope=class)
    """

    def __init__(self, what: str, path: str, age: int, ask: Send, clock: Callable[[], float]) -> None:
        self._what, self._path, self._age = what, path, age
        self._ask, self._clock = ask, clock
        self._lock = threading.Lock()
        self._next = 0.0
        self._value: T | None = None

    def __call__(self) -> T | None:
        with self._lock:
            due = self._clock() >= self._next
            if due:
                self._next = self._clock() + self._age
        if due:
            threading.Thread(target=self.refresh, daemon=True).start()
        return self._value

    def refresh(self) -> None:
        """An error keeps the last answer."""
        try:
            answer = self._ask("GET", f"https://api.github.com/repos/{NAME}{self._path}", {
                "Accept": "application/vnd.github+json", "User-Agent": "clawdigger",
                "X-GitHub-Api-Version": API_VERSION}, None)
        except PlatformError as error:
            log.info("%s is not known: %s", self._what, error)
            return
        value = self._read(answer) if isinstance(answer, dict) else None
        if value is not None:
            self._value = value

    def _read(self, answer: dict[str, Any]) -> T | None:
        raise NotImplementedError


class Stars(_Known[int]):
    """The number of stars at GitHub. @relation(REV-059, scope=class)"""

    def __init__(self, ask: Send = send, clock: Callable[[], float] = time.time) -> None:
        super().__init__("the number of stars", "", AGE, ask, clock)

    def _read(self, answer: dict[str, Any]) -> int | None:
        count = answer.get("stargazers_count")
        return count if isinstance(count, int) else None


class Newest(_Known[str]):
    """The version of the newest release. @relation(REV-091, scope=class)"""

    def __init__(self, ask: Send = send, clock: Callable[[], float] = time.time) -> None:
        super().__init__("the newest release", "/releases/latest", RELEASE_AGE, ask, clock)

    def _read(self, answer: dict[str, Any]) -> str | None:
        version = str(answer.get("tag_name")).removeprefix("v")
        return version if _VERSION.fullmatch(version) else None


def is_newer(newest: str | None, own: str) -> bool | None:
    """``None``: the two cannot be compared, because one is not known or not from a release.

    @relation(REV-091, scope=function)
    """
    if newest is None or own == _OWN_BUILD or not _VERSION.fullmatch(own):
        return None
    return _numbers(newest) > _numbers(own)


def _numbers(version: str) -> tuple[int, ...]:
    return tuple(int(part) for part in version.split("."))
