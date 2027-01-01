"""What programs ask the service to do, over the API and the MCP server.

The API only puts a small file for each action into a folder of its own. The service takes it away, checks every right once
more, and writes the result into the database. So only the service decides what costs money.

@relation(REV-099, REV-100, PROP-049, scope=file)
"""

from __future__ import annotations

import contextlib
import json
import os
import re
import secrets
from dataclasses import asdict, dataclass, field, fields
from enum import StrEnum
from pathlib import Path

from clawdigger.access import WRITE, Token

API, MCP = "api", "mcp"

#: Also the answer if it exists, so that nobody can find out what a token must not see.
MISSING = "This does not exist, or this access token may not see it."


class Name(StrEnum):
    PAUSE = "pause"
    RESUME = "resume"
    ACTIVATE = "activate"
    DEACTIVATE = "deactivate"
    SEARCH = "search"
    REVIEW = "review"
    ESTIMATE = "estimate"
    START = "start"
    STOP = "stop"


#: These cost money, or let automatic reviews begin that do. They need a budget.
SPENDING = (Name.RESUME, Name.ACTIVATE, Name.REVIEW, Name.START)
#: These name a job, and not a repository.
ABOUT_A_JOB = (Name.START, Name.STOP)

MAX_WAITING = 100  # actions, in case the service does not run

_ID = re.compile(r"[0-9a-f]{32}")


@dataclass(frozen=True)
class Action:
    """``number`` is that of a pull request, or of the job for ``ABOUT_A_JOB``. Times are seconds since 1970, 0: not given."""

    name: str
    token: str
    way: str  # ``API`` or ``MCP``
    repository: str = ""
    number: int = 0
    deep: bool = False
    quiet: bool = False  # activate without writing on GitHub
    batch: bool = False
    start_at: float = 0.0
    finish_by: float = 0.0
    max_dollars: float = 0.0
    at_once: bool = False  # stop without finishing what has begun
    id: str = field(default_factory=lambda: secrets.token_hex(16))


class FullError(Exception):
    """Too many actions wait, so the service probably does not run."""


class Actions:
    def __init__(self, folder: Path) -> None:
        self._folder = folder

    def give(self, action: Action) -> None:
        """The service never sees half of it."""
        if len(self._files()) >= MAX_WAITING:
            raise FullError
        new = self._folder / f"new-{action.id}"
        new.write_text(json.dumps(asdict(action)), encoding="utf-8")
        os.replace(new, self._file(action.id))

    def is_waiting(self, number: str) -> bool:
        return bool(_ID.fullmatch(number)) and self._file(number).exists()

    def waiting(self) -> list[Action]:
        """The oldest first. What is no action is removed."""
        found = []
        for path in self._files():
            if action := _read(path):
                found.append(action)
            else:
                path.unlink(missing_ok=True)
        return found

    def finish(self, action: Action) -> None:
        self._file(action.id).unlink(missing_ok=True)

    def _files(self) -> list[Path]:
        found = []
        for path in self._folder.glob("*.json"):
            if _ID.fullmatch(path.stem):
                with contextlib.suppress(FileNotFoundError):  # the service has just taken it away
                    found.append((path.stat().st_mtime_ns, path))
        return [path for _, path in sorted(found)]

    def _file(self, number: str) -> Path:
        return self._folder / f"{number}.json"


def _read(path: Path) -> Action | None:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        action = Action(**data)
    except (OSError, ValueError, TypeError):
        return None
    kinds = {"str": str, "int": int, "bool": bool, "float": (int, float)}
    fits = all(isinstance(value := getattr(action, one.name), kinds[str(one.type)])
               and (one.type == "bool" or not isinstance(value, bool)) for one in fields(Action))
    return action if fits and action.id == path.stem and action.name in list(Name) else None


def may_write(token: Token, way: str) -> bool:
    return (token.rights.api if way == API else token.rights.mcp) == WRITE


def refusal(token: Token, action: Action) -> str:
    """Why this token may not do that, or an empty text. Which repositories it may see is a question of its own.

    @relation(REV-098, REV-100, scope=function)
    """
    if not may_write(token, action.way):
        return "This access token may only read here. Its owner can change that on the web page."
    if action.name in SPENDING and token.rights.budget <= 0:
        return ("This costs money, or lets reviews begin that do, and this access token has no budget. Its owner can give "
                "it one on the web page.")
    return ""
