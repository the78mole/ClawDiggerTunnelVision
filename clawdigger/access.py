"""Access keys with which programs use the API and the MCP server.

People create them on the web page, which writes one small file per key into a folder of its own. The container of the
API can only read that folder. The files contain no key, only its hash.

@relation(REV-095, PROP-047, scope=file)
"""

from __future__ import annotations

import hashlib
import hmac
import json
import logging
import os
import re
import secrets
from collections.abc import Collection
from dataclasses import asdict, dataclass
from pathlib import Path

from clawdigger.control import Control
from clawdigger.settings import Settings

log = logging.getLogger("clawdigger")

#: Every key may read. ``SECURITY``: also findings that could be security holes.
READ, SECURITY = "read", "security"
RIGHTS = (READ, SECURITY)
DAYS = 90  # until a key ends, as the web page suggests
MAX_DAYS = 366
MAX_NAME = 60

_ID = re.compile(r"[0-9a-f]{16}")
# The beginning tells people and programs that search for leaked keys what this is.
_SECRET = re.compile(r"clawdigger_[0-9a-f]{16}_[A-Za-z0-9_-]{43}")


@dataclass(frozen=True)
class Creator:
    """Who has created a key. ``number`` is that of the GitHub account, 0: signed in with the password."""

    name: str
    number: int = 0


@dataclass(frozen=True)
class Key:
    id: str
    name: str
    rights: tuple[str, ...]
    repositories: tuple[str, ...] | None  # None: all, also those that come later
    created: float
    until: float
    creator: Creator
    hash: str

    def may(self, right: str) -> bool:
        return right in self.rights

    def may_see(self, repository: str) -> bool:
        return self.repositories is None or repository.lower() in {name.lower() for name in self.repositories}


class Keys:
    def __init__(self, folder: Path) -> None:
        self._folder = folder

    @property
    def possible(self) -> bool:
        """Whether this process can write here, as in ``Control``."""
        return self._folder.is_dir() and os.access(self._folder, os.W_OK)

    def create(self, name: str, rights: Collection[str], repositories: Collection[str] | None, creator: Creator,
               now: float, until: float) -> tuple[Key, str]:
        """Also the secret, which nobody can see again later."""
        number = secrets.token_hex(8)
        secret = f"clawdigger_{number}_{secrets.token_urlsafe(32)}"
        key = Key(number, name, tuple(right for right in RIGHTS if right == READ or right in rights),
                  None if repositories is None else tuple(repositories), now, until, creator, _hash(secret))
        new = self._folder / f"new-{number}"
        new.write_text(json.dumps(asdict(key)), encoding="utf-8")
        os.replace(new, self._file(number))  # the API never sees half of it
        return key, secret

    def revoke(self, number: str) -> Key | None:
        """The key that no longer holds."""
        key = self._read(number) if _ID.fullmatch(number) else None
        if key:
            self._file(number).unlink(missing_ok=True)
        return key

    def all(self) -> list[Key]:
        """The newest first."""
        found = [self._read(path.stem) for path in self._folder.glob("*.json") if _ID.fullmatch(path.stem)]
        return sorted((key for key in found if key), key=lambda key: key.created, reverse=True)

    def find(self, secret: str) -> Key | None:
        """Only says whose key it is. Whether it still holds: ``is_valid``."""
        if not _SECRET.fullmatch(secret):
            return None
        wanted = _hash(secret)
        return next((key for key in self.all() if hmac.compare_digest(key.hash, wanted)), None)

    def _file(self, number: str) -> Path:
        return self._folder / f"{number}.json"

    def _read(self, number: str) -> Key | None:
        try:
            data = json.loads(self._file(number).read_text(encoding="utf-8"))
            repositories = data.pop("repositories")
            return Key(**data | {"rights": tuple(data["rights"]), "creator": Creator(**data["creator"]),
                                 "repositories": None if repositories is None else tuple(repositories)})
        except FileNotFoundError:
            return None
        except (OSError, ValueError, TypeError, KeyError) as error:
            log.error("the access key %s is not readable and does not hold: %s", number, error)
            return None


def is_valid(key: Key, settings: Settings, control: Control, now: float) -> bool:
    """Whether the key has not ended and its creator could still sign in to the web page."""
    if now >= key.until:
        return False
    if key.creator.number:
        ways = settings.github_sign_in
        return ways is not None and control.is_still_listed(ways.accounts, key.creator.number, key.creator.name)
    return settings.password is not None and settings.password.name == key.creator.name


def _hash(secret: str) -> str:
    """Without salt and slowness, because nobody can guess 256 random bits."""
    return hashlib.sha256(secret.encode()).hexdigest()
