"""Everything the service remembers, in one SQLite file.

@relation(REV-021, REV-022, scope=file)
"""

from __future__ import annotations

import json
import sqlite3
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from clawdigger.provider import Answer, Usage

VERSION = 1
_SCHEMA = """
CREATE TABLE repositories (name TEXT PRIMARY KEY, first_seen REAL NOT NULL) STRICT;
CREATE TABLE jobs (
    id INTEGER PRIMARY KEY,
    repository TEXT NOT NULL,
    number INTEGER NOT NULL,
    head TEXT NOT NULL,
    target TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    requested INTEGER NOT NULL DEFAULT 0,
    force INTEGER NOT NULL DEFAULT 0,
    state TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created REAL NOT NULL,
    ready_at REAL NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    model TEXT NOT NULL DEFAULT ''
) STRICT;
-- The same state of a pull request is reviewed twice only on request.
CREATE UNIQUE INDEX one_job_per_commit ON jobs (repository, number, head) WHERE requested = 0;
CREATE INDEX waiting_jobs ON jobs (state, ready_at);
CREATE TABLE answers (
    job INTEGER NOT NULL REFERENCES jobs (id),
    step INTEGER NOT NULL,
    data TEXT NOT NULL,
    usage TEXT NOT NULL,
    PRIMARY KEY (job, step)
) STRICT;
CREATE TABLE spending (
    at REAL NOT NULL,
    job INTEGER NOT NULL REFERENCES jobs (id),
    model TEXT NOT NULL,
    input INTEGER NOT NULL,
    output INTEGER NOT NULL,
    cache_write INTEGER NOT NULL,
    cache_read INTEGER NOT NULL,
    dollars REAL NOT NULL
) STRICT;
CREATE INDEX spending_by_time ON spending (at);
CREATE TABLE reviews (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    at REAL NOT NULL,
    model TEXT NOT NULL,
    lines INTEGER NOT NULL,
    dollars REAL NOT NULL,
    data TEXT NOT NULL,
    text TEXT NOT NULL
) STRICT;
CREATE TABLE signs_of_life (name TEXT PRIMARY KEY, at REAL NOT NULL) STRICT;
"""

#: ``before`` marks pull requests that were open when the service saw the repository first.
STATES = ("before", "waiting", "running", "done", "skipped", "refused", "superseded", "failed")


@dataclass(frozen=True)
class Job:
    id: int
    repository: str
    number: int
    head: str
    target: str  # newest commit of the target branch when the job was created
    title: str
    description: str
    requested: bool
    force: bool
    state: str
    reason: str
    created: float
    ready_at: float
    attempts: int
    model: str  # model of the answers kept so far


class StoreError(Exception):
    """The database cannot be used."""


class Store:
    """One connection. Every thread needs its own."""

    def __init__(self, path: Path) -> None:
        try:
            self._db = sqlite3.connect(path, isolation_level=None, timeout=30)
            self._db.row_factory = sqlite3.Row
            self._db.execute("PRAGMA journal_mode = WAL")
            self._db.execute("PRAGMA foreign_keys = ON")
            with self._transaction():
                version = self._db.execute("PRAGMA user_version").fetchone()[0]
                if version == 0:
                    for statement in _SCHEMA.split(";\n"):
                        self._db.execute(statement)
                    self._db.execute(f"PRAGMA user_version = {VERSION}")
                elif version != VERSION:
                    raise StoreError(f"{path} was written by another version (schema {version}, needed {VERSION})")
        except sqlite3.Error as error:
            raise StoreError(f"{path}: {error}") from error

    def close(self) -> None:
        self._db.close()

    @contextmanager
    def _transaction(self) -> Iterator[None]:
        self._db.execute("BEGIN IMMEDIATE")
        try:
            yield
        except BaseException:
            self._db.execute("ROLLBACK")
            raise
        self._db.execute("COMMIT")

    # Repositories and signs of life --------------------------------------

    def is_known(self, repository: str) -> bool:
        return self._db.execute("SELECT 1 FROM repositories WHERE name = ?", (repository,)).fetchone() is not None

    def add_repository(self, repository: str, now: float) -> None:
        self._db.execute("INSERT OR IGNORE INTO repositories VALUES (?, ?)", (repository, now))

    def sign_of_life(self, name: str, now: float) -> None:
        self._db.execute("INSERT OR REPLACE INTO signs_of_life VALUES (?, ?)", (name, now))

    def last_sign_of_life(self, name: str) -> float | None:
        row = self._db.execute("SELECT at FROM signs_of_life WHERE name = ?", (name,)).fetchone()
        return row and row["at"]

    # Jobs ----------------------------------------------------------------

    def add_job(
        self, repository: str, number: int, head: str, target: str, title: str, description: str, *,
        now: float, ready_at: float, state: str = "waiting", reason: str = "", requested: bool = False,
        force: bool = False,
    ) -> int | None:
        """Adds a job and replaces waiting ones of the same pull request.

        Returns ``None`` if this commit already has a job that nobody asked to repeat.
        """
        with self._transaction():
            if not requested and self._db.execute(
                "SELECT 1 FROM jobs WHERE repository = ? AND number = ? AND head = ?", (repository, number, head)
            ).fetchone():
                return None
            self._db.execute(
                "UPDATE jobs SET state = 'superseded', reason = 'a newer job replaced it' "
                "WHERE repository = ? AND number = ? AND state = 'waiting'", (repository, number))
            return self._db.execute(
                "INSERT INTO jobs (repository, number, head, target, title, description, requested, force, state, "
                "reason, created, ready_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
                (repository, number, head, target, title, description, requested, force, state, reason, now, ready_at),
            ).lastrowid

    def latest_job(self, repository: str, number: int) -> Job | None:
        return self._job("WHERE repository = ? AND number = ? ORDER BY id DESC LIMIT 1", repository, number)

    def job(self, number: int) -> Job | None:
        return self._job("WHERE id = ?", number)

    def jobs(self, limit: int = 50) -> list[Job]:
        rows = self._db.execute("SELECT * FROM jobs WHERE state != 'before' ORDER BY id DESC LIMIT ?", (limit,))
        return [_job(row) for row in rows]

    def next_job(self, now: float) -> Job | None:
        """Takes the oldest job that is ready and marks it as running."""
        with self._transaction():
            job = self._job("WHERE state = 'waiting' AND ready_at <= ? ORDER BY force DESC, id LIMIT 1", now)
            if job:
                self._db.execute("UPDATE jobs SET state = 'running' WHERE id = ?", (job.id,))
        return job

    def finish(self, job: Job, state: str, reason: str = "") -> None:
        self._db.execute("UPDATE jobs SET state = ?, reason = ? WHERE id = ?", (state, reason, job.id))

    def postpone(self, job: Job, ready_at: float, reason: str, attempts: int | None = None) -> None:
        self._db.execute(
            "UPDATE jobs SET state = 'waiting', ready_at = ?, reason = ?, attempts = ? WHERE id = ?",
            (ready_at, reason, job.attempts if attempts is None else attempts, job.id))

    def continue_interrupted(self) -> int:
        """Jobs that ran when the service stopped start again, with the answers they already have."""
        return self._db.execute("UPDATE jobs SET state = 'waiting' WHERE state = 'running'").rowcount

    def _job(self, condition: str, *values: object) -> Job | None:
        row = self._db.execute(f"SELECT * FROM jobs {condition}", values).fetchone()  # fixed texts only
        return _job(row) if row else None

    # Answers, cost and results -------------------------------------------

    def begin(self, job: Job, model: str) -> None:
        """Answers of another model do not fit to the rest of the review."""
        with self._transaction():
            if job.model != model:
                self._db.execute("DELETE FROM answers WHERE job = ?", (job.id,))
                self._db.execute("UPDATE jobs SET model = ? WHERE id = ?", (model, job.id))

    def answer(self, job: Job, step: int) -> Answer | None:
        row = self._db.execute("SELECT data, usage FROM answers WHERE job = ? AND step = ?", (job.id, step)).fetchone()
        return Answer(json.loads(row["data"]), Usage(**json.loads(row["usage"]))) if row else None

    def keep_answer(self, job: Job, step: int, answer: Answer) -> None:
        self._db.execute("INSERT OR REPLACE INTO answers VALUES (?, ?, ?, ?)",
                         (job.id, step, json.dumps(answer.data), json.dumps(vars(answer.usage))))

    def spend(self, job: Job, model: str, usage: Usage, now: float) -> None:
        self._db.execute("INSERT INTO spending VALUES (?, ?, ?, ?, ?, ?, ?, ?)", (
            now, job.id, model, usage.input, usage.output, usage.cache_write, usage.cache_read, usage.cost(model)))

    def spent(self) -> list[tuple[float, float]]:
        return [(row["at"], row["dollars"]) for row in self._db.execute("SELECT at, dollars FROM spending ORDER BY at")]

    def keep_review(self, job: Job, model: str, lines: int, dollars: float, data: dict[str, Any], text: str,
                    now: float) -> None:
        with self._transaction():
            self._db.execute("INSERT OR REPLACE INTO reviews VALUES (?, ?, ?, ?, ?, ?, ?)", (
                job.id, now, model, lines, dollars, json.dumps(data), text.encode("utf-8", "backslashreplace").decode()))
            self._db.execute("UPDATE jobs SET state = 'done', reason = '' WHERE id = ?", (job.id,))
            self._db.execute("DELETE FROM answers WHERE job = ?", (job.id,))

    def review(self, job: int) -> sqlite3.Row | None:
        return self._db.execute("SELECT * FROM reviews WHERE job = ?", (job,)).fetchone()

    def earlier_reviews(self, model: str) -> list[tuple[int, float]]:
        """Lines and cost of the last reviews with this model."""
        rows = self._db.execute(
            "SELECT lines, dollars FROM reviews WHERE model = ? ORDER BY at DESC LIMIT 20", (model,))
        return [(row["lines"], row["dollars"]) for row in rows]


def _job(row: sqlite3.Row) -> Job:
    return Job(**{**dict(row), "requested": bool(row["requested"]), "force": bool(row["force"])})
