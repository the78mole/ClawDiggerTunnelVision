"""What the web page and the service have to tell each other: what a person has set there, known accounts, and the
repositories in which the GitHub App is installed.

A folder of its own with small files, so the web page needs no write access to the database.
"""

from __future__ import annotations

import contextlib
import json
import logging
import os
import tempfile
from collections.abc import Collection, Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from urllib.parse import quote, unquote

from clawdigger.settings import Settings, Unknown

log = logging.getLogger("clawdigger")

#: What a person has chosen for a repository: reviews also in the pull requests, or only on the web page.
PUBLISH, QUIET = "publish", "quiet"
_ENDED = " ended"
_ACTIVE = "active-"


@dataclass(frozen=True)
class Found:
    """The repositories in which the GitHub App is installed, with their default branches."""

    at: float = 0.0
    branches: Mapping[str, str] | None = None  # None: GitHub has never answered
    error: str = ""  # of the last attempt

    def has(self, repository: str) -> bool:
        return repository.lower() in {name.lower() for name in self.branches or {}}


@dataclass(frozen=True)
class Setup:
    """The settings file in a repository. Without ``exists`` and ``pull``, a person has to create it.

    @relation(REV-087, scope=class)
    """

    exists: bool = False
    pull: str = ""  # address of the pull request that adds it
    refused: str = ""  # why there is none
    removed: bool = False  # there was a file, so its absence is a decision, and nothing is proposed
    file: str = ""  # which file counts, empty: the usual one
    overruled: str = ""  # a second one, which has no effect
    unknown: tuple[Unknown, ...] = ()  # entries that the service does not know and leaves out


#: What versions before the folder ``.clawdigger`` know. They cannot read a state with anything else.
_ALWAYS = ("exists", "pull", "refused", "removed")


class Control:
    def __init__(self, folder: Path) -> None:
        self._folder = folder

    @property
    def possible(self) -> bool:
        """Whether this process can write here. Without the volume, the folder is missing or belongs to the read-only image."""
        return self._folder.is_dir() and os.access(self._folder, os.W_OK)

    # Pauses: one empty file per paused repository --------------------------

    def paused_since(self, repository: str) -> float | None:
        """Time from which the repository is paused, ``None`` if it is not."""
        try:
            return self._pause(repository).stat().st_mtime
        except FileNotFoundError:
            return None

    def pause(self, repository: str) -> None:
        """A pause that has begun already keeps its time. @relation(REV-049, scope=function)"""
        if self.paused_since(repository) is None:
            self._pause(repository).touch()

    def end_pause(self, repository: str) -> None:
        """@relation(REV-049, scope=function)"""
        self._pause(repository).unlink(missing_ok=True)

    # Repositories of the GitHub App: the service writes the list, the web page can ask for a new one ---

    def found(self) -> Found:
        """@relation(REV-085, scope=function)"""
        data = self._read("found")
        return Found(**data) if data else Found()

    def keep_found(self, found: Found) -> None:
        self._write("found", json.dumps(vars(found)))

    def search(self) -> None:
        """@relation(REV-085, scope=function)"""
        (self._folder / "search").touch()

    @property
    def is_searching(self) -> bool:
        return (self._folder / "search").exists()

    def finish_search(self) -> None:
        (self._folder / "search").unlink(missing_ok=True)

    # Activated repositories: one file each. It stays when somebody ends that, so the service can clean up ---

    def activated(self) -> dict[str, str]:
        """The repositories that are active because of the web page, with ``PUBLISH`` or ``QUIET``."""
        return {name: state for name, state in self._activations().items() if not state.endswith(_ENDED)}

    def deactivated(self) -> dict[str, str]:
        """Those that were active before, with the same choice."""
        return {name: state.removesuffix(_ENDED) for name, state in self._activations().items() if state.endswith(_ENDED)}

    def activate(self, repository: str, choice: str) -> None:
        """@relation(REV-086, scope=function)"""
        self.end_pause(repository)
        self._first_look(repository).touch()  # before, so that no look comes in between
        self._write(self._activation(repository), choice)

    def deactivate(self, repository: str) -> None:
        """@relation(REV-086, REV-128, scope=function)"""
        self.finish_order(repository)
        if choice := self.activated().get(repository):
            self._write(self._activation(repository), choice + _ENDED)

    def begins_anew(self, repository: str) -> bool:
        """Whether the repository was activated and the service has not looked at it since.

        @relation(REV-128, scope=function)
        """
        return self._first_look(repository).exists()

    def finish_first_look(self, repository: str) -> None:
        self._first_look(repository).unlink(missing_ok=True)

    def _first_look(self, repository: str) -> Path:
        return self._folder / f"first-{quote(repository, safe='')}"

    def _activation(self, repository: str) -> str:
        return f"{_ACTIVE}{quote(repository, safe='')}"

    def _activations(self) -> dict[str, str]:
        found = {}
        for path in sorted(self._folder.glob(f"{_ACTIVE}*")):
            state = path.read_text(encoding="ascii", errors="replace")
            if state.removesuffix(_ENDED) in (PUBLISH, QUIET):
                found[unquote(path.name.removeprefix(_ACTIVE))] = state
        return found

    # Settings files in the repositories ------------------------------------

    def setup(self, repository: str) -> Setup | None:
        """``None``: the service has not looked yet."""
        data = self._read(self._setup_file(repository))
        if not data:
            return None
        known = {name: value for name, value in data.items() if hasattr(Setup, name)}  # a newer version may write more
        entries = self._read(self._unknown_file(repository)).get("entries", ())
        return Setup(**known | {"unknown": tuple(Unknown(*entry) for entry in entries)})

    def keep_setup(self, repository: str, setup: Setup) -> None:
        # A file of its own, because versions before it could not read the other one any more after a step back.
        self._write(self._unknown_file(repository), json.dumps({"entries": setup.unknown}))
        self._write(self._setup_file(repository), json.dumps(
            {name: value for name, value in vars(setup).items() if name != "unknown" and (value != getattr(Setup, name) or name in _ALWAYS)}))

    def _unknown_file(self, repository: str) -> str:
        return f"unknown-{quote(repository, safe='')}"

    def _setup_file(self, repository: str) -> str:
        return f"setup-{quote(repository, safe='')}"

    def _read(self, name: str) -> dict[str, Any]:
        """Without a usable file, it is as if there were none. The service then writes it again."""
        try:
            data = json.loads((self._folder / name).read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return {}
        return data if isinstance(data, dict) else {}

    def _write(self, name: str, text: str) -> None:
        """Nobody ever sees half of it."""
        new = self._folder / f"new-{name}"
        new.write_text(text, encoding="utf-8")
        os.replace(new, self._folder / name)

    # Orders for a review of the whole repository: one line per repository ---

    def order(self, repository: str) -> str:
        """The order that the service has not carried out yet, or an empty string."""
        try:
            return self._order(repository).read_text(encoding="utf-8")
        except FileNotFoundError:
            return ""

    def give_order(self, repository: str, order: str) -> None:
        """Replaces an order that still waits. The service never sees half of it. @relation(REV-052, scope=function)"""
        new = self._folder / f"new-{quote(repository, safe='')}"
        new.write_text(order, encoding="utf-8")
        os.replace(new, self._order(repository))

    def finish_order(self, repository: str) -> None:
        self._order(repository).unlink(missing_ok=True)

    # Reviews that wait and should start now: one file per job with the name of the person ---

    def start(self, job: int, person: str) -> None:
        """The service never sees half of it. Without a sign-in, ``person`` is empty.

        @relation(REV-072, scope=function)
        """
        new = self._folder / f"new-start-{job}"
        new.write_text(person, encoding="utf-8")
        os.replace(new, self._folder / f"start-{job}")

    def starts(self) -> dict[int, str]:
        """The jobs that the service has not started yet, and who wants that."""
        found = {}
        for path in self._folder.glob("start-*"):
            number = path.name.removeprefix("start-")
            if number.isdecimal():
                with contextlib.suppress(FileNotFoundError):  # the service has just carried it out
                    found[int(number)] = path.read_text(encoding="utf-8", errors="replace")
        return found

    def finish_start(self, job: int) -> None:
        (self._folder / f"start-{job}").unlink(missing_ok=True)

    # Accounts: for each name of the settings the number of the account that first used it here ---
    #
    # On GitHub, somebody else can take a name after its owner has changed it. The number never changes.

    def is_listed(self, listed: Collection[int | str], number: int, login: str) -> bool:
        """Whether the list contains this account. Another account that has taken over a name does not count.

        @relation(REV-058, REV-125, scope=function)
        """
        if number in listed:
            return True
        name = login.lower()
        if not number or name not in listed:
            return False
        try:
            known = self._first_account(self._account(name), number)
        except (OSError, ValueError) as error:
            log.error("%s is not let in: the number of this account cannot be kept in the volume control (%s). Take over "
                      "compose.yml once more, or write the number %d into the settings", name, error, number)
            return False
        if known != number:
            log.warning("%s is not let in: this name belonged to account %d and now belongs to account %d. If that is "
                        "right, delete %s", name, known, number, self._account(name))
        return known == number

    def is_still_listed(self, listed: Collection[int | str], number: int, login: str) -> bool:
        """The same for an account that was let in before. Only reads, so that an old account cannot take a name back
        whose kept number was deleted for somebody else.

        @relation(REV-125, scope=function)
        """
        if number in listed:
            return True
        name = login.lower()
        if not number or name not in listed:
            return False
        try:
            return int(self._account(name).read_text(encoding="ascii")) == number
        except FileNotFoundError:
            return False
        except (OSError, ValueError) as error:
            log.error("the kept number of %s is not readable: %s", name, error)
            return False

    def is_blocked(self, listed: Collection[int | str], number: int, login: str) -> bool:
        """Whether the list contains this account, or its name, or a name it had here when that was listed.

        So a block also holds for an earlier owner of the name. The number in the list blocks only one account.

        @relation(REV-125, scope=function)
        """
        if number in listed:
            return True
        name = login.lower()
        if name in listed:
            try:
                self._blocked(name, number).touch()
            except OSError as error:
                log.warning("%s would not stay blocked under a new name: %s", name, error)
            return True
        return bool(number) and any(
            self._blocked(other, number).exists() or _number_in(self._account(other)) == number
            for other in listed if isinstance(other, str))

    def _first_account(self, path: Path, number: int) -> int:
        """Keeps the number if there is none yet. The web page and the service may do that at the same time.

        @relation(REV-125, scope=function)
        """
        if not path.exists():
            handle, new = tempfile.mkstemp(prefix="new-account-", dir=self._folder)
            try:
                with open(handle, "w", encoding="ascii") as file:
                    file.write(str(number))
                with contextlib.suppress(FileExistsError):
                    os.link(new, path)
            finally:
                os.unlink(new)
        return int(path.read_text(encoding="ascii"))

    def _account(self, name: str) -> Path:
        return self._folder / f"account-{quote(name, safe='')}"

    def _blocked(self, name: str, number: int) -> Path:
        """One file for each account, because several can use a blocked name one after the other."""
        return self._folder / f"blocked-{quote(name, safe='')}-{number}"

    def _order(self, repository: str) -> Path:
        return self._folder / f"order-{quote(repository, safe='')}"

    def _pause(self, repository: str) -> Path:
        return self._folder / f"pause-{quote(repository, safe='')}"


class Repositories:
    """Where the service is active: the repositories of its settings, and those that were activated on the web page.

    @relation(REV-086, scope=class)
    """

    def __init__(self, settings: Settings, control: Control) -> None:
        self._settings, self._control = settings, control
        self._fixed = {name.lower() for name in settings.repositories}

    def is_fixed(self, repository: str) -> bool:
        """Whether the settings contain it. Then the web page can only pause it."""
        return repository.lower() in self._fixed

    def active(self) -> tuple[str, ...]:
        return (*self._settings.repositories, *(name for name in self._control.activated() if not self.is_fixed(name)))

    def inactive(self) -> tuple[str, ...]:
        """The other ones in which the GitHub App is installed."""
        active = {name.lower() for name in self.active()}
        return tuple(name for name in sorted(self._control.found().branches or {}, key=str.lower)
                     if name.lower() not in active)

    def publishes(self, repository: str) -> bool:
        """Whether the service writes there."""
        if self.is_fixed(repository):
            return repository in self._settings.publish
        return self._control.activated().get(repository) == PUBLISH


def _number_in(path: Path) -> int | None:
    try:
        return int(path.read_text(encoding="ascii"))
    except (OSError, ValueError):
        return None
