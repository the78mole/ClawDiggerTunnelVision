"""The review rules are complete and every source is listed."""

import re
from pathlib import Path

from clawdigger.settings import FOR_REQUIREMENTS, PACKS

RULES = Path(__file__).resolve().parent.parent / "clawdigger" / "rules"
FILES = ["search.md", "sequence.md", "verify.md", "severity.md", "clean-code.md", "requirements.md", "status.md",
         "scope.md",
         *(f"packs/{name}.md" for name in PACKS)]
KEY = re.compile(r"\[([A-Z][A-Z0-9-]*)\](?!\()")
RULE = re.compile(r"^- \*\*([A-Z]+(?:-[A-Z]+)?-\d\d)\b.*$", re.MULTILINE)


def read(name: str) -> str:
    return (RULES / name).read_text(encoding="utf-8")


def sources() -> dict[str, set[str]]:
    """Key of every source with the files that use it according to the table."""
    rows = [line.split(" | ") for line in read("SOURCES.md").splitlines() if line.startswith("| ")]
    return {row[0][2:]: set(row[-1].rstrip(" |").split(", ")) for row in rows[1:]}


def test_ids_are_unique() -> None:
    ids = [match[1] for name in FILES for match in RULE.finditer(read(name))]
    assert len(ids) > 100
    assert len(ids) == len(set(ids))


def test_every_pack_has_a_file_and_the_other_way_round() -> None:
    """@relation(REV-060, scope=function)"""
    assert {path.stem for path in (RULES / "packs").iterdir()} == set(PACKS)
    assert set(FOR_REQUIREMENTS) < set(PACKS)


def test_every_rule_names_a_source() -> None:
    without = [m[1] for name in FILES for m in RULE.finditer(read(name)) if not KEY.search(m[0])]
    assert without == []


def test_sources_match_the_rules() -> None:
    used: dict[str, set[str]] = {}
    for name in FILES:
        for key in KEY.findall(read(name)):
            used.setdefault(key, set()).add(name)
    assert sources() == used
