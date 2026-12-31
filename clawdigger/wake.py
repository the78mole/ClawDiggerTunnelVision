"""Which repositories a webhook has named. The receiver writes it, the service takes it away.

One empty file per repository in a folder of its own. So the receiver, which the internet can reach, needs no access
to the database or to the orders of the web page, and many webhooks at once become one look.

@relation(REV-002, REV-022, PROP-040, scope=file)
"""

from __future__ import annotations

from pathlib import Path
from urllib.parse import quote


class Wake:
    def __init__(self, folder: Path) -> None:
        self._folder = folder

    def name(self, repository: str) -> None:
        self._note(repository).touch()

    def take(self, repository: str) -> bool:
        """Whether a webhook has named the repository since the last time."""
        note = self._note(repository)
        if not note.exists():  # first, because on a read-only folder every attempt to remove it fails
            return False
        note.unlink(missing_ok=True)
        return True

    def _note(self, repository: str) -> Path:
        return self._folder / quote(repository, safe="")
