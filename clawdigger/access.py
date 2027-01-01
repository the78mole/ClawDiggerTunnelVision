"""Access tokens with which programs use the API and the MCP server.

Everybody who may sign in to the web page creates and manages their own there. The page writes one small file per token into
a folder of its own, which the container of the API can only read. The files contain no token, only its hash.

@relation(REV-095, scope=file)
"""

from __future__ import annotations

import hashlib
import hmac
import json
import logging
import os
import re
import secrets
import threading
from dataclasses import asdict, dataclass, replace
from pathlib import Path

from clawdigger.control import Control
from clawdigger.limits import month_began
from clawdigger.settings import Settings
from clawdigger.store import Store

log = logging.getLogger("clawdigger")

#: What a token may do with the API, and separately with the MCP server. ``WRITE`` includes ``READ``.
NONE, READ, WRITE = LEVELS = ("none", "read", "write")
DAYS = 90  # until a token ends, as the web page suggests
MAX_DAYS = 366
MAX_NAME = 60
MAX_BUDGET = 10_000  # dollars per month

_ID = re.compile(r"[0-9a-f]{16}")
# The beginning tells people and programs that search for leaked tokens what this is.
_SECRET = re.compile(r"clawdigger_[0-9a-f]{16}_[A-Za-z0-9_-]{43}")


@dataclass(frozen=True)
class Creator:
    """A person who has signed in. ``number`` is that of the GitHub account, 0: signed in with the password."""

    name: str
    number: int = 0

    def is_same(self, other: Creator) -> bool:
        """An account of GitHub can change its name, and somebody else can then take the old one."""
        return self.number == other.number and (self.number != 0 or self.name == other.name)


@dataclass(frozen=True)
class Rights:
    api: str
    mcp: str
    security: bool  # also findings that could be security holes
    repositories: tuple[str, ...] | None  # None: all, also those that come later
    budget: float = 0.0  # dollars per month, for what the token asks for

    def may_see(self, repository: str) -> bool:
        return self.repositories is None or repository.lower() in {name.lower() for name in self.repositories}


@dataclass(frozen=True)
class Token:
    id: str
    name: str
    rights: Rights
    created: float
    until: float
    creator: Creator
    hash: str


class Tokens:
    def __init__(self, folder: Path) -> None:
        self._folder = folder
        self._lock = threading.Lock()  # so that a change does not bring back a token that somebody revokes

    @property
    def possible(self) -> bool:
        """Whether this process can write here, as in ``Control``."""
        return self._folder.is_dir() and os.access(self._folder, os.W_OK)

    def create(self, name: str, rights: Rights, creator: Creator, now: float, until: float) -> tuple[Token, str]:
        """Also the secret, which nobody can see again later."""
        number = secrets.token_hex(8)
        secret = f"clawdigger_{number}_{secrets.token_urlsafe(32)}"
        token = Token(number, name, rights, now, until, creator, _hash(secret))
        self._write(token)
        return token, secret

    def change(self, token: Token, name: str, rights: Rights) -> None:
        """Holds from the next request on. The end stays. @relation(REV-098, scope=function)"""
        with self._lock:
            if self._file(token.id).exists():
                self._write(replace(token, name=name, rights=rights))

    def revoke(self, token: Token) -> None:
        with self._lock:
            self._file(token.id).unlink(missing_ok=True)

    def of(self, creator: Creator) -> list[Token]:
        """The newest first. @relation(REV-098, scope=function)"""
        return sorted((token for token in self._all() if token.creator.is_same(creator)),
                      key=lambda token: token.created, reverse=True)

    def get(self, number: str, creator: Creator) -> Token | None:
        """Nothing for a token of somebody else. @relation(REV-098, scope=function)"""
        token = self.by_id(number)
        return token if token and token.creator.is_same(creator) else None

    def by_id(self, number: str) -> Token | None:
        """Of anybody, for the service."""
        return self._read(number) if _ID.fullmatch(number) else None

    def find(self, secret: str) -> Token | None:
        """Only says which token it is. Whether it still holds: ``is_valid``."""
        if not _SECRET.fullmatch(secret):
            return None
        wanted = _hash(secret)
        return next((token for token in self._all() if hmac.compare_digest(token.hash, wanted)), None)

    def _all(self) -> list[Token]:
        found = [self._read(path.stem) for path in self._folder.glob("*.json") if _ID.fullmatch(path.stem)]
        return [token for token in found if token]

    def _file(self, number: str) -> Path:
        return self._folder / f"{number}.json"

    def _write(self, token: Token) -> None:
        new = self._folder / f"new-{token.id}"
        new.write_text(json.dumps(asdict(token)), encoding="utf-8")
        os.replace(new, self._file(token.id))  # the API never sees half of it

    def _read(self, number: str) -> Token | None:
        try:
            data = json.loads(self._file(number).read_text(encoding="utf-8"))
            names = data["rights"].pop("repositories")
            rights = Rights(**data["rights"], repositories=None if names is None else tuple(names))
            return Token(**data | {"rights": rights, "creator": Creator(**data["creator"])})
        except FileNotFoundError:
            return None
        except (OSError, ValueError, TypeError, KeyError, AttributeError) as error:
            log.error("the access token %s is not readable and does not hold: %s", number, error)
            return None


def is_valid(token: Token, settings: Settings, control: Control, now: float) -> bool:
    """Whether the token has not ended and its creator could still sign in to the web page.

    @relation(REV-130, scope=function)
    """
    if now >= token.until:
        return False
    creator = token.creator
    if creator.number:
        ways = settings.github_sign_in
        return ways is not None and control.is_still_listed(ways.accounts, creator.number, creator.name)
    return settings.password is not None and settings.password.name == creator.name


def spent_this_month(token: Token, settings: Settings, store: Store, now: float) -> float:
    """Dollars. The month is the one of the limits. @relation(REV-100, scope=function)"""
    return store.token_spent(token.id, month_began(settings.limits, now).timestamp())


def _hash(secret: str) -> str:
    """Without salt and slowness, because nobody can guess 256 random bits. @relation(REV-130, scope=function)"""
    return hashlib.sha256(secret.encode()).hexdigest()
