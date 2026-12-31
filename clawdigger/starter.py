"""The first settings file of a repository: its text, the pull request that adds it, and the link to create it by hand.

@relation(REV-087, REV-090, scope=file)
"""

from __future__ import annotations

from pathlib import Path
from urllib.parse import quote, urlencode

from clawdigger.project import REPOSITORY
from clawdigger.settings import REPO_FILE

#: Never used for anything else, so it also shows whether there was such a pull request before.
BRANCH = "clawdigger/settings"
TITLE = "chore: add settings for ClawDigger"
_GUIDE = f"{REPOSITORY}/blob/main/docs/installation.md#settings-in-a-repository"
BODY = f"""This repository was activated in ClawDigger and has no `{REPO_FILE}` yet. This pull request adds one.

It contains the settings with the defaults of ClawDigger. Change or extend what you need, here or later. \
Where your installation has other values under `review`, those in this file win: delete the lines that you \
do not want to set here. If you close this pull request, ClawDigger goes on with the settings of the \
installation and does not open another one.

[What the settings mean]({_GUIDE})
"""
#: All settings with their defaults. A test compares the file with ReviewSettings.
TEXT = Path(__file__).with_name("clawdigger_default.yml").read_text(encoding="utf-8")


def link(url: str, repository: str, branch: str) -> str:
    """The page of GitHub on which a person can create the file."""
    return f"{url}/{quote(repository)}/new/{quote(branch)}?{urlencode({'filename': REPO_FILE, 'value': TEXT})}"
