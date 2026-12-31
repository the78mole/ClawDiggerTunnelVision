"""Tests of the release notes.

@relation(DEL-008, scope=file)
"""

import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "tools"))

import release_notes

BODY = """<!-- from the template -->
## Summary

<!-- Which problem
does it solve? -->
Reviews start sooner.

### Details

- One minute is enough.

Issue: #

## Approach

Internal.
"""


@pytest.mark.parametrize("body, expected", [
    (BODY, "Reviews start sooner.\n\n### Details\n\n- One minute is enough."),
    (BODY.replace("\n", "\r\n"), "Reviews start sooner.\n\n### Details\n\n- One minute is enough."),
    ("## Zusammenfassung\n\nKürzer.\n\nIssue: #12", "Kürzer.\n\nIssue: #12"),
    ("## Summary\n\n```sh\n# restart\n~~~\n## b\n```\n\nDone.\n\n## Approach\n\nx", "```sh\n# restart\n~~~\n## b\n```\n\nDone."),
    ("```\n## Summary\nx\n```\n## Summary\ny", "y"),
    ("## Summary\n\n```pytest``` runs.\n\n## Approach\n\nx", "```pytest``` runs."),
    ("Only a text", ""),
    ("", ""),
    (None, ""),
])
def test_summary(body, expected):
    assert release_notes.summary(body) == expected


def pull(number, body="## Summary\n\nText", merged="2026-12-31T00:00:00Z"):
    return {"number": number, "title": f"feat: {number}", "body": body, "merged_at": merged}


def test_every_pull_request_since_the_last_release_once(monkeypatch, capsys):
    answers = {
        "compare/v1.0.0...c": {"commits": [{"sha": "a"}, {"sha": "b"}, {"sha": "c"}]},
        "commits/a/pulls": [pull(1)],
        "commits/b/pulls": [pull(1), pull(3, merged=None)],
        "commits/c/pulls": [pull(2, body=None)],
    }
    monkeypatch.setattr(release_notes, "api", answers.__getitem__)
    assert release_notes.main(["v1.0.0", "c"]) == 0
    assert capsys.readouterr().out == "## feat: 1 (#1)\n\nText\n\n## feat: 2 (#2)\n"


def test_first_release(monkeypatch):
    monkeypatch.setattr(release_notes, "api", {"commits/c/pulls": [pull(1)]}.__getitem__)
    assert [found["number"] for found in release_notes.pulls("", "c")] == [1]
