"""The diagrams of docs/database.md show the database as it is."""

from __future__ import annotations

import re
import sqlite3
from pathlib import Path

import pytest

from clawdigger.store import STATES, VERSION, Store

DOCS = Path(__file__).resolve().parent.parent / "docs"
#: Full tables stand in one diagram. Others show only the column that a line leads to.
EXCERPTS = (["INTEGER id PK"], ["INTEGER comment PK"])


@pytest.fixture
def database(tmp_path: Path) -> sqlite3.Connection:
    Store(tmp_path / "clawdigger.sqlite3").close()
    return sqlite3.connect(tmp_path / "clawdigger.sqlite3")


def _schema(database: sqlite3.Connection) -> tuple[dict[str, list[str]], set[str]]:
    """Columns of every table and the lines of the foreign keys, both as Mermaid writes them."""
    tables, lines = {}, set()
    for (table,) in database.execute("SELECT name FROM sqlite_master WHERE type = 'table'").fetchall():
        columns = database.execute(f"PRAGMA table_info({table})").fetchall()
        keys = [name for _, name, _, _, _, key in columns if key]
        foreign = {row[3]: row[2] for row in database.execute(f"PRAGMA foreign_key_list({table})")}
        tables[table] = []
        for _, name, kind, required, _, key in columns:
            marks = ",".join(["PK"] * bool(key) + ["FK"] * (name in foreign))
            empty = "" if required or key else '"or NULL"'
            tables[table].append(" ".join(filter(None, [kind, name, marks, empty])))
        for name, target in foreign.items():
            lines.add(f'{target} ||--{"o|" if keys == [name] else "o{"} {table} : "{name}"')
    return tables, lines


@pytest.mark.parametrize("name", ["database.md", "database_de.md"])
def test_diagrams_match_the_database(name: str, database: sqlite3.Connection) -> None:
    text = (DOCS / name).read_text(encoding="utf-8")
    overview, *details = re.findall(r"^```mermaid\n(.*?)^```$", text, flags=re.MULTILINE | re.DOTALL)
    tables, foreign = _schema(database)

    shown: dict[str, list[str]] = {}
    for table, body in re.findall(r"^    (\w+) \{\n(.*?)^    \}$", "".join(details), flags=re.MULTILINE | re.DOTALL):
        columns = [line.strip() for line in body.splitlines()]
        if columns not in EXCERPTS:
            assert table not in shown
            shown[table] = columns
    assert shown == tables

    def lines(diagram: str) -> set[str]:
        return {line.strip() for line in diagram.splitlines() if "--" in line or ".." in line}

    assert {line for line in lines(overview) if "--" in line} == foreign
    assert lines("".join(details)) == lines(overview)
    assert set(re.findall(r"\b(?:{})\b".format("|".join(tables)), overview)) == set(tables)
    for line in lines(overview) - foreign:  # links by value
        left, right, column = re.fullmatch(r'(\w+) \|o\.\.o\{ (\w+) : "(\w+)"', line).groups()
        assert any(entry.split()[1] == column for entry in tables[right])
        assert left in tables


@pytest.mark.parametrize(("name", "counts"), [
    ("database.md", "{} tables in schema version {} "), ("database_de.md", "{} Tabellen in Schema-Version {} ")])
def test_text_knows_version_tables_and_states(name: str, counts: str, database: sqlite3.Connection) -> None:
    text = (DOCS / name).read_text(encoding="utf-8")
    tables, _ = _schema(database)
    assert counts.format(len(tables), VERSION) in text
    assert all(f"- **`{table}`**" in text for table in tables)
    rows = "".join(line.split(" | ")[0] for line in text.split("| `jobs.state` |")[1].split("\n\n")[0].splitlines())
    assert set(re.findall(r"`(\w+)`", rows)) == set(STATES)


def test_both_languages_show_the_same_diagrams() -> None:
    english, german = (re.findall(r"```mermaid.*?```", (DOCS / name).read_text(encoding="utf-8"), flags=re.DOTALL)
                       for name in ("database.md", "database_de.md"))
    assert english == german
