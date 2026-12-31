"""What the web page and the service have to tell each other: what a person has set there, and known accounts.

A folder of its own with small files, so the web page needs no write access to the database.

@relation(REV-049, REV-052, REV-058, REV-072, PROP-016, PROP-042, scope=file)
"""

from __future__ import annotations

import contextlib
import logging
import os
import tempfile
from collections.abc import Collection
from pathlib import Path
from urllib.parse import quote

log = logging.getLogger("clawdigger")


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
        """A pause that has begun already keeps its time."""
        if self.paused_since(repository) is None:
            self._pause(repository).touch()

    def end_pause(self, repository: str) -> None:
        self._pause(repository).unlink(missing_ok=True)

    # Orders for a review of the whole repository: one line per repository ---

    def order(self, repository: str) -> str:
        """The order that the service has not carried out yet, or an empty string."""
        try:
            return self._order(repository).read_text(encoding="utf-8")
        except FileNotFoundError:
            return ""

    def give_order(self, repository: str, order: str) -> None:
        """Replaces an order that still waits. The service never sees half of it."""
        new = self._folder / f"new-{quote(repository, safe='')}"
        new.write_text(order, encoding="utf-8")
        os.replace(new, self._order(repository))

    def finish_order(self, repository: str) -> None:
        self._order(repository).unlink(missing_ok=True)

    # Reviews that wait and should start now: one file per job with the name of the person ---

    def start(self, job: int, person: str) -> None:
        """The service never sees half of it. Without a sign-in, ``person`` is empty."""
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
        """Whether the list contains this account. Another account that has taken over a name does not count."""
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

    def is_blocked(self, listed: Collection[int | str], number: int, login: str) -> bool:
        """Whether the list contains this account, or its name, or a name it had here when that was listed.

        So a block also holds for an earlier owner of the name. The number in the list blocks only one account.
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
        """Keeps the number if there is none yet. The web page and the service may do that at the same time."""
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


def _number_in(path: Path) -> int | None:
    try:
        return int(path.read_text(encoding="ascii"))
    except (OSError, ValueError):
        return None
