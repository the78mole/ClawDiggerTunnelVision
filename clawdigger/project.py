"""Links to the project ClawDigger itself, for the corner of the web page.

@relation(REV-059, PROP-043, scope=file)
"""

from __future__ import annotations

import logging
import threading
import time
from collections.abc import Callable

from clawdigger.github import API_VERSION, Send, send
from clawdigger.platform import PlatformError

log = logging.getLogger("clawdigger")

NAME = "the78mole/ClawDiggerTunnelVision"
REPOSITORY = f"https://github.com/{NAME}"
PAGES = "https://the78mole.github.io/ClawDiggerTunnelVision/"
SPONSOR = "https://github.com/sponsors/the78mole"

AGE = 6 * 3600  # seconds until the number of stars is asked for again, also after an error


class Stars:
    """The number of stars at GitHub. The page never waits for it, and without an answer it shows none.

    The web page asks, not the browser, so no visitor is known to anybody else.
    """

    def __init__(self, ask: Send = send, clock: Callable[[], float] = time.time) -> None:
        self._ask, self._clock = ask, clock
        self._lock = threading.Lock()
        self._next = 0.0
        self._count: int | None = None

    def __call__(self) -> int | None:
        with self._lock:
            due = self._clock() >= self._next
            if due:
                self._next = self._clock() + AGE
        if due:
            threading.Thread(target=self.refresh, daemon=True).start()
        return self._count

    def refresh(self) -> None:
        try:
            answer = self._ask("GET", f"https://api.github.com/repos/{NAME}", {
                "Accept": "application/vnd.github+json", "User-Agent": "clawdigger",
                "X-GitHub-Api-Version": API_VERSION}, None)
        except PlatformError as error:
            log.info("the number of stars is not known: %s", error)
            return
        count = answer.get("stargazers_count") if isinstance(answer, dict) else None
        if isinstance(count, int):
            self._count = count
