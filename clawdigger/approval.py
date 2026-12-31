"""Decides whether the service approves a pull request. Only fixed rules, no model is asked.

@relation(REV-011, REV-088, PROP-046, scope=file)
"""

from __future__ import annotations

import re
from collections.abc import Iterable, Mapping
from dataclasses import dataclass
from typing import Any

from clawdigger.platform import Platform, Pull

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
           not_files: Iterable[str]) -> Decision:
    """``review`` is from ``Store.written_review``. What costs no request comes first."""
    if pull.fork:
        return Decision("no", "The pull request comes from a fork.")
    if pull.draft:
        return Decision("no", "The pull request is a draft.")
    if pull.author == platform.own_name():
        return Decision("no", "Nobody can approve a pull request of their own.")
    if review and (review["busy"] or review["state"] == "waiting"):
        return Decision("wait", "The review is not finished.")
    if not review or review["head"] != pull.head or review["state"] != "done" or not review["verdict"]:
        return Decision("no", "There is no finished review of this commit.")
    if review["pending"]:
        return Decision("no", "There are open findings.")
    if not all(talk.closed for talk in platform.conversations(repository, pull.number).values()):
        return Decision("no", "There are open conversations.")
    # With another target branch, the same commit can bring more changes than the review has seen.
    if platform.merge_base(repository, pull.base_branch, pull.head) != review["base"]:
        return Decision("no", "The target branch is not the one of the review.")
    if path := next((path for path in platform.changed_files(repository, pull.number) if matches(path, not_files)), ""):
        return Decision("no", "The change contains files that only a person may approve.", path)
    return _checks(platform.ci(repository, pull.head))


def _checks(found: Mapping[str, str]) -> Decision:
    if failed := [name for name, state in found.items() if state == "failed"]:
        return Decision("no", "The checks are not green.", failed[0])
    if "running" in found.values():
        return Decision("wait", "The checks are not finished.")
    if "passed" not in found.values():
        return Decision("no", "There are no checks.")
    return Decision("yes")


def matches(path: str, patterns: Iterable[str]) -> bool:
    """Patterns as in ``ignore``. Upper and lower case count as the same, so that no other spelling helps."""
    return any(re.fullmatch(_expression(pattern), path, re.IGNORECASE | re.DOTALL) for pattern in patterns)


def _expression(pattern: str) -> str:
    signs = {"**/": "(?:.*/)?", "**": ".*", "*": "[^/]*", "?": "[^/]"}
    return "".join(signs.get(part, re.escape(part)) for part in re.split(r"(\*\*/|\*\*|\*|\?)", pattern))
