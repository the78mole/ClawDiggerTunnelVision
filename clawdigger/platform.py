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
    fork: bool = True  # whether the change comes from another repository, also if that is not known
    conflict: bool | None = None  # with the target branch. ``None``: not known (yet), as always in ``open_pulls``


@dataclass(frozen=True)
class Access:
    """How git reads a repository."""

    address: str
    user: str
    token: str


@dataclass(frozen=True)
class Remark:
    """A comment on one line of the new version of a file, or with line 0 on the whole file."""

    path: str
    line: int
    text: str


@dataclass(frozen=True)
class Post:
    """A comment or review that already stands in a pull request."""

    id: int
    author: str
    text: str


@dataclass(frozen=True)
class Placed(Post):
    """A comment on a line of a file. ``line`` is the one it was written for, 0: the whole file."""

    path: str
    line: int


@dataclass(frozen=True)
class Approval(Post):
    """An approval of a pull request, also one that does not count any more."""

    commit: str
    stands: bool


@dataclass(frozen=True)
class Spoken(Post):
    """A comment in the conversation of a pull request or of an issue."""

    number: int  # of the pull request, 0: it belongs to an issue
    author_id: int
    created: str  # times as the platform writes them, which can be compared as texts
    updated: str


@dataclass(frozen=True)
class Conversation:
    id: str
    closed: bool
    by: str  # who has closed it
    answered: bool = False  # whether there is a comment after the first one


@dataclass(frozen=True)
class Check:
    """How a review appears among the checks of a commit."""

    status: str  # "queued", "in_progress" or "completed"
    conclusion: str  # only of a completed one: "success", "neutral" or "skipped". None of them blocks a merge.
    title: str
    summary: str


class Platform(Protocol):
    def open_pulls(self, repository: str) -> list[Pull]: ...

    def pull(self, repository: str, number: int) -> Pull: ...

    def file(self, repository: str, path: str) -> str | None:
        """Text of a file on the default branch. ``None``: there is no such file."""

    def newest_commit(self, repository: str, branch: str) -> str: ...

    def default_commit(self, repository: str) -> str:
        """The newest commit of the default branch."""

    def group(self, repository: str, login: str, account: int) -> str:
        """``maintainers``, ``collaborators`` or ``outside``."""

    def access(self, repository: str) -> Access: ...

    def spoken(self, repository: str, since: str) -> list[Spoken]:
        """Comments that were written or changed since then, the oldest first.

        Those of issues are among them, or a long list of them would hide where to go on.
        """

    def installed(self) -> dict[str, str]:
        """All repositories to which this service has access, with the names of their default branches."""

    # Only these functions write, and only for repositories in which the service may.

    def propose_file(self, repository: str, path: str, text: str, branch: str, title: str, body: str) -> str:
        """Opens a pull request that adds a file, and gives its address.

        If there ever was one from ``branch``, also a closed one, it gives that instead.
        """

    def own_name(self) -> str:
        """The author of what this service writes."""

    def comments(self, repository: str, number: int) -> list[Post]: ...

    def reviews(self, repository: str, number: int) -> list[Post]: ...

    def remarks(self, repository: str, number: int) -> list[Placed]: ...

    def conversations(self, repository: str, number: int) -> dict[int, Conversation]:
        """The conversations on lines, by the ID of their first comment."""

    def close_conversation(self, repository: str, conversation: str) -> None:
        """Marks it as resolved. Needs more rights than everything else."""

    def mark_seen(self, repository: str, comment: int) -> None:
        """Puts a sign on a comment of a person that it was read. Needs a right of its own."""

    def show_check(self, repository: str, head: str, job: int, run: int | None, address: str, check: Check) -> int:
        """Adds a check to a commit, or changes ``run``, and gives its ID. Needs a right of its own.

        ``address`` is the page with more about it.
        """

    def write_issue(self, repository: str, title: str, text: str, mark: str, number: int) -> int:
        """Gives its number. It replaces issue ``number``, or if this is 0 a recent one that starts with ``mark``."""

    def write_advisory(self, repository: str, title: str, text: str, mark: str, severity: str) -> str:
        """A private draft about security holes. Gives its address, also if one that starts with ``mark`` exists.

        Needs a right of its own, and the platform does not have such drafts for every repository.
        """

    def visible_lines(self, repository: str, base: str, head: str) -> dict[str, set[int]]:
        """Lines of the new files that the platform shows in the change. Only they can get a remark."""

    def write_comment(self, repository: str, number: int, text: str, replaces: int | None) -> None: ...

    def rewrite_remark(self, repository: str, remark: int, text: str) -> None:
        """Replaces the text of a comment on a line that this service has written."""

    def rewrite_review(self, repository: str, number: int, review: int, text: str) -> None:
        """Replaces the text of a review that this service has written. Its comments on lines stay."""

    def write_file_remark(self, repository: str, number: int, commit: str, remark: Remark) -> None:
        """A comment on a file that the pull request changes. It has a conversation like one on a line."""

    def write_review(self, repository: str, number: int, commit: str | None, text: str, remarks: list[Remark]) -> None:
        """A review that neither approves nor blocks. ``commit`` is ``None`` if it is no longer in the pull request."""

    # Only for repositories in ``approve``.

    def approvals(self, repository: str, number: int) -> list[Approval]:
        """Those that stand and all reviews that were dismissed, of everybody."""

    def approve(self, repository: str, number: int, commit: str, text: str) -> None:
        """Approves this commit, and not what was pushed after it."""

    def dismiss(self, repository: str, number: int, review: int, reason: str) -> None: ...

    def merge_base(self, repository: str, branch: str, head: str) -> str:
        """The commit from which on the change of a pull request into ``branch`` counts."""

    def changed_files(self, repository: str, number: int) -> list[str]:
        """Also the earlier names of moved files. An error if there are too many to see all."""

    def ci(self, repository: str, commit: str) -> dict[str, str]:
        """The checks of a commit without those of this service: "passed", "running", "failed" or "skipped"."""
