"""Decides whether the service approves a pull request. Only fixed rules, no model is asked.

@relation(REV-011, scope=file)
"""

from __future__ import annotations

import re
from collections.abc import Iterable, Mapping
from dataclasses import dataclass
from typing import Any

from clawdigger.platform import Platform, Pull
from clawdigger.settings import ReviewSettings

#: First line of an approval. A person who dismisses it leaves this line as it is.
MARK = "<!-- clawdigger:approval -->"
#: First line of an approval that this service has taken back itself.
WITHDRAWN_MARK = "<!-- clawdigger:withdrawn -->"

NEW_PUSH = "There was a new push."


@dataclass(frozen=True)
class Decision:
    """``state``: "yes", "no", or "wait" as long as the review or the checks are not finished."""

    state: str
    reason: str = ""  # one of the fixed texts
    detail: str = ""  # only for the log


def decide(platform: Platform, repository: str, pull: Pull, review: Mapping[str, Any] | None,
           settings: ReviewSettings) -> Decision:
    """``review`` is from ``Store.written_review``. What costs no request comes first."""
    if settings.only_people_approve:
        return Decision("no", "As long as there is an unknown entry under approve, only a person approves pull requests here.")
    if pull.fork:
        return Decision("no", "The pull request comes from a fork.")
    if pull.draft:
        return Decision("no", "The pull request is a draft.")
    if pull.author == platform.own_name():
        return Decision("no", "Nobody can approve a pull request of their own.")
    wait = Decision("wait", "The review is not finished.") if review and (
        review["busy"] or review["state"] == "waiting") else None
    if not review or not review["base"]:
        return wait or Decision("no", "There is no finished review of this commit.")
    # While another review waits, perhaps for days, an approval that stands still has to go if something else is wrong.
    return _of_reviewed(platform, repository, pull, review, settings, wait)


def _of_reviewed(platform: Platform, repository: str, pull: Pull, review: Mapping[str, Any], settings: ReviewSettings,
                 wait: Decision | None) -> Decision:
    """@relation(REV-088, REV-129, scope=function)"""
    if not wait and (review["state"] != "done" or not review["verdict"]):
        return Decision("no", "There is no finished review of this commit.")
    if review["state"] == "done" and review["pending"]:
        return Decision("no", "There are open findings.")
    if not all(talk.closed for talk in platform.conversations(repository, pull.number).values()):
        return Decision("no", "There are open conversations.")
    # With another target branch, the same commit can bring more changes than the review has seen.
    if platform.merge_base(repository, pull.base_branch, pull.head) != review["base"]:
        return Decision("no", "The target branch is not the one of the review.")
    if review["unread"]:
        return Decision("no", "The change contains files that the review does not read.", review["unread"][0])
    files = platform.changed_files(repository, pull.number)
    if path := next((path for path in files if matches(path, settings.not_approved)), ""):
        return Decision("no", "The change contains files that only a person may approve.", path)
    checks = _checks(platform.ci(repository, pull.head))
    return wait if wait and checks.state == "yes" else checks


def _checks(found: Mapping[str, str]) -> Decision:
    """@relation(REV-129, scope=function)"""
    if failed := [name for name, state in found.items() if state == "failed"]:
        return Decision("no", "The checks are not green.", failed[0])
    if "running" in found.values():
        return Decision("wait", "The checks are not finished.")
    if "passed" not in found.values():
        return Decision("no", "There are no checks.")
    return Decision("yes")


def matches(path: str, patterns: Iterable[str]) -> bool:
    """Whether one of the patterns covers a file, here without git, because there may be no copy of the repository.

    Covers at least what git covers with the same pattern in ``ignore``, a test compares both. In addition, a pattern always covers everything
    below a folder, and upper and lower case count as the same. So in doubt a person decides.

    @relation(REV-129, scope=function)
    """
    return any(_covers(pattern, path) for pattern in patterns)


def _covers(pattern: str, path: str) -> bool:
    if re.search(r"\[[^\]]*\[[:.=]", pattern):  # such as [[:digit:]], which Python does not know
        return True
    try:
        return bool(re.fullmatch(f"{_expression(pattern.rstrip('/'))}(?:/.*)?", path, re.IGNORECASE | re.DOTALL))
    except re.error:  # such as [z-a]
        return True


_SIGNS = {"**/": "(?:.*/)?", "**": ".*", "*": "[^/]*", "?": "[^/]"}


def _expression(pattern: str) -> str:
    return "".join(_part(part) for part in re.split(r"(\*\*/|\*\*|\*|\?|\\.|\[[!^]?\]?[^\]]*\])", pattern))


def _part(part: str) -> str:
    if part in _SIGNS:
        return _SIGNS[part]
    if match := re.fullmatch(r"\[([!^]?)(.+)\]", part, re.DOTALL):  # one of these characters
        inner = re.sub(r"([\\\[\]&~|^])", r"\\\1", match[2])
        return f"[{'^' if match[1] else ''}{inner}]"
    return re.escape(part[1:] if len(part) == 2 and part.startswith("\\") else part)
