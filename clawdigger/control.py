"""What a person has set on the web page. The page writes it, the service reads it.

A folder of its own with small files, so the web page needs no write access to the database.

@relation(REV-049, REV-052, PROP-016, scope=file)
"""

from __future__ import annotations

import os
from pathlib import Path
from urllib.parse import quote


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

    def _order(self, repository: str) -> Path:
        return self._folder / f"order-{quote(repository, safe='')}"

    def _pause(self, repository: str) -> Path:
        return self._folder / f"pause-{quote(repository, safe='')}"
