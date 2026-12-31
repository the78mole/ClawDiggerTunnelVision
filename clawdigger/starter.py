"""The first settings file of a repository: its text, the pull request that adds it, and the link to create it by hand.

@relation(REV-087, scope=file)
"""

from __future__ import annotations

from urllib.parse import quote, urlencode

from clawdigger.project import REPOSITORY
from clawdigger.settings import REPO_FILE

#: Never used for anything else, so it also shows whether there was such a pull request before.
BRANCH = "clawdigger/settings"
TITLE = "chore: add settings for ClawDigger"
_GUIDE = f"{REPOSITORY}/blob/main/docs/installation.md#settings-in-a-repository"
BODY = f"""This repository was activated in ClawDigger and has no `{REPO_FILE}` yet. This pull request adds one.

Every setting in it is commented out, so it changes nothing until you edit it. If you close this pull request, \
ClawDigger goes on with its defaults and does not open another one.

[What the settings mean]({_GUIDE})
"""
TEXT = f"""# Settings of ClawDigger for this repository. They are only read from the target branch.
# Lines with "#" are examples and have no effect. All settings: {_GUIDE}

# language: German            # of the reviews, by its English name. Default: English
# effort: medium              # low, medium or high
# clean_code:
#   principles: [DRY, KISS]   # only these, or "enabled: false"
# ignore: [docs/generated/**] # in addition to lock files and other generated files
# batch: [outside]            # whose automatic reviews use the Batch API: cheaper, but hours later
# after_push: true            # review the new part after every push
# rules: []                   # additional rules: kicad, vhdl, embedded, freertos, arduino, automotive
# approve:
#   enabled: true             # approve pull requests by fixed rules. Read the guide first
# enabled: false              # no reviews in this repository
"""


def link(url: str, repository: str, branch: str) -> str:
    """The page of GitHub on which a person can create the file."""
    return f"{url}/{quote(repository)}/new/{quote(branch)}?{urlencode({'filename': REPO_FILE, 'value': TEXT})}"
