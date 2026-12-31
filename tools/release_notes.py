"""Release notes: the section "Summary" of every pull request since the last release.

GitHub itself only lists the titles ("What's Changed"). That list comes after this text.

@relation(DEL-008, scope=file)
"""

import json
import os
import re
import subprocess
import sys
from typing import Any

_COMMENT = re.compile(r"<!--.*?-->", re.DOTALL)
_SECTION = re.compile(r"^## (?:Summary|Zusammenfassung)[ \t]*$(.*?)(?=^#{1,2} |\Z)", re.MULTILINE | re.DOTALL)
_NO_ISSUE = re.compile(r"^Issue: #?[ \t]*$", re.MULTILINE)


def api(path: str) -> Any:
    """Answer of GitHub. ``gh`` takes the token and the repository from the environment."""
    done = subprocess.run(["gh", "api", f"repos/{os.environ['GH_REPO']}/{path}"], check=True, stdout=subprocess.PIPE)
    return json.loads(done.stdout)


def summary(body: str | None) -> str:
    """The section "Summary" of a description, without the comments of the template."""
    # On GitHub, a description has the line ends of Windows if it was written in the browser.
    section = _SECTION.search(_COMMENT.sub("", (body or "").replace("\r\n", "\n")))
    return _NO_ISSUE.sub("", section[1]).strip() if section else ""


def pulls(previous: str, head: str) -> list[dict[str, Any]]:
    """The merged pull requests after the tag ``previous``, oldest first. Without a tag only those of ``head``."""
    commits = [commit["sha"] for commit in api(f"compare/{previous}...{head}")["commits"]] if previous else [head]
    found = {pull["number"]: pull for commit in commits for pull in api(f"commits/{commit}/pulls") if pull["merged_at"]}
    return list(found.values())


def notes(found: list[dict[str, Any]]) -> str:
    return "\n\n".join(f"## {pull['title']} (#{pull['number']})\n\n{summary(pull['body'])}".strip() for pull in found)


def main(arguments: list[str]) -> int:
    previous, head = arguments
    print(notes(pulls(previous, head)))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
