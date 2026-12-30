"""What the service needs from a platform that hosts repositories.

The rest of the service only knows ``Platform``. GitHub is the only one so far.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Protocol


class PlatformError(Exception):
    """The platform gave no usable answer. ``status`` is the HTTP status, 0 without any answer."""

    def __init__(self, text: str, status: int = 0) -> None:
        super().__init__(text)
        self.status = status


@dataclass(frozen=True)
class Pull:
    number: int
    head: str
    base: str
    base_branch: str
    title: str
    body: str
    draft: bool
    open: bool
    author: str
    author_id: int


@dataclass(frozen=True)
class Access:
    """How git reads a repository."""

    address: str
    user: str
    token: str


class Platform(Protocol):
    def open_pulls(self, repository: str) -> list[Pull]: ...

    def pull(self, repository: str, number: int) -> Pull: ...

    def newest_commit(self, repository: str, branch: str) -> str: ...

    def group(self, repository: str, login: str, account: int) -> str:
        """``maintainers``, ``collaborators`` or ``outside``."""

    def access(self, repository: str) -> Access: ...
