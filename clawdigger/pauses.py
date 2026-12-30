"""Repositories that are paused on the web page.

One empty file per paused repository, in a folder of its own. So the web page can pause a
repository without write access to the database.

@relation(REV-049, PROP-016, scope=file)
"""

from __future__ import annotations

from pathlib import Path
from urllib.parse import quote


class Pauses:
    def __init__(self, folder: Path) -> None:
        self._folder = folder

    @property
    def possible(self) -> bool:
        """Installations from before this folder existed do not have it. There nothing is paused."""
        return self._folder.is_dir()

    def since(self, repository: str) -> float | None:
        """Time from which the repository is paused, ``None`` if it is not."""
        try:
            return self._file(repository).stat().st_mtime
        except FileNotFoundError:
            return None

    def begin(self, repository: str) -> None:
        """A pause that has begun already keeps its time."""
        if self.since(repository) is None:
            self._file(repository).touch()

    def end(self, repository: str) -> None:
        self._file(repository).unlink(missing_ok=True)

    def _file(self, repository: str) -> Path:
        return self._folder / quote(repository, safe="")
