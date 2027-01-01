"""Everything the service remembers, in one SQLite file."""

from __future__ import annotations

import json
import secrets
import sqlite3
from collections.abc import Collection, Iterator, Mapping
from contextlib import contextmanager
from dataclasses import dataclass, replace
from pathlib import Path
from typing import Any

from clawdigger.commands import Command
from clawdigger.provider import BATCH_SHARE, Answer, Usage
from clawdigger.review import Progress

#: Begins the reason of a job that waits for a limit. Failed attempts from before are still counted then.
LIMIT = "limit: "

#: In the place of a person, if somebody without a sign-in pressed a button there. No account can have this name.
WEB_PAGE = "web page"

#: Seconds without a sign of life after which the service counts as stuck.
SILENCE = 900

#: Begins the hidden first line of an answer.
NOTE_MARK = "<!-- clawdigger:note:"

#: One entry per version of the database. An older file gets the missing ones.
_SCHEMAS = ("""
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
""", """
ALTER TABLE jobs ADD COLUMN author_group TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN marker TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN estimate REAL NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN batch_since REAL;
CREATE TABLE conversations (job INTEGER PRIMARY KEY REFERENCES jobs (id), data TEXT NOT NULL) STRICT;
-- Taken back, but the model may have answered already. Then the answer costs money.
CREATE TABLE cancelled_batches (id TEXT PRIMARY KEY, job INTEGER NOT NULL REFERENCES jobs (id)) STRICT;
""", """
-- Reviews that are written to the platform. "guide" is what the model says about the change.
CREATE TABLE posts (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    state TEXT NOT NULL DEFAULT 'waiting',
    reason TEXT NOT NULL DEFAULT '',
    ready_at REAL NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    guide TEXT
) STRICT;
""", """
ALTER TABLE jobs ADD COLUMN deep INTEGER NOT NULL DEFAULT 0;
-- Comments up to this time were read, as the platform writes the time.
ALTER TABLE repositories ADD COLUMN comments_until TEXT NOT NULL DEFAULT '';
-- Comments whose command was carried out.
CREATE TABLE commands (comment INTEGER PRIMARY KEY, repository TEXT NOT NULL, at REAL NOT NULL) STRICT;
-- Short answers that wait to be written into a pull request.
CREATE TABLE notes (
    id INTEGER PRIMARY KEY,
    repository TEXT NOT NULL,
    number INTEGER NOT NULL,
    text TEXT NOT NULL,
    ready_at REAL NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0
) STRICT;
""", """
-- Result and number of open findings, as they stand in the pull request.
ALTER TABLE posts ADD COLUMN verdict TEXT NOT NULL DEFAULT '';
ALTER TABLE posts ADD COLUMN pending INTEGER NOT NULL DEFAULT 0;
-- Entries among the checks of a commit. "run" is their ID on the platform, 0 if it refused the entry.
CREATE TABLE checks (job INTEGER PRIMARY KEY REFERENCES jobs (id), run INTEGER NOT NULL, shown TEXT NOT NULL) STRICT;
""", """
-- Fixed texts in languages that are not part of the program. "text" is the English one.
CREATE TABLE texts (
    language TEXT NOT NULL,
    text TEXT NOT NULL,
    translation TEXT NOT NULL,
    PRIMARY KEY (language, text)
) STRICT;
""", """
-- Who caused what. "comment" is the comment with the command, NULL: nobody asked, or it was not recorded.
ALTER TABLE jobs ADD COLUMN comment INTEGER;
ALTER TABLE posts ADD COLUMN comment INTEGER;
ALTER TABLE spending ADD COLUMN comment INTEGER;
-- Empty if the command was refused, or is older than this column.
ALTER TABLE commands ADD COLUMN command TEXT NOT NULL DEFAULT '';
ALTER TABLE commands ADD COLUMN author TEXT NOT NULL DEFAULT '';
""", """
-- Reviews of a whole repository are jobs with the number 0. "left_out" are the files that are too large.
-- "issue" has the findings, and "advisory" is the address of the draft with the confidential ones. "refused" is
-- why there is none. "mark" names both on GitHub, also if the numbers of jobs start again with a new database.
-- "ended" is why the review stopped before the last part.
CREATE TABLE whole_reviews (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    left_out TEXT NOT NULL,
    issue INTEGER NOT NULL DEFAULT 0,
    advisory TEXT NOT NULL DEFAULT '',
    refused TEXT NOT NULL DEFAULT '',
    mark TEXT NOT NULL,
    ended TEXT NOT NULL DEFAULT ''
) STRICT;
-- "data" is the finished review of the part. A skipped part is never begun.
CREATE TABLE parts (
    job INTEGER NOT NULL REFERENCES jobs (id),
    number INTEGER NOT NULL,
    lines INTEGER NOT NULL,
    files TEXT NOT NULL,
    skipped INTEGER NOT NULL DEFAULT 0,
    data TEXT,
    PRIMARY KEY (job, number)
) STRICT;
""", """
-- Whether the conversations are closed, as the list of findings shows it, by the numbers of their first comments.
-- Empty: not recorded.
ALTER TABLE posts ADD COLUMN conversations TEXT NOT NULL DEFAULT '';
""", """
-- How far the review of a job is: see ``review.Progress``.
CREATE TABLE progress (job INTEGER PRIMARY KEY REFERENCES jobs (id), data TEXT NOT NULL) STRICT;
""", """
-- Pull requests that know since their last review that a limit holds the next one up. "kind" is the kind of note.
CREATE TABLE told (
    repository TEXT NOT NULL,
    number INTEGER NOT NULL,
    kind TEXT NOT NULL,
    PRIMARY KEY (repository, number, kind)
) STRICT;
""", """
-- Several parts of a whole repository can wait for their batches side by side. "part" is 0 for everything else.
ALTER TABLE answers RENAME TO old_answers;
CREATE TABLE answers (
    job INTEGER NOT NULL REFERENCES jobs (id),
    part INTEGER NOT NULL DEFAULT 0,
    step INTEGER NOT NULL,
    data TEXT NOT NULL,
    usage TEXT NOT NULL,
    PRIMARY KEY (job, part, step)
) STRICT;
INSERT INTO answers (job, step, data, usage) SELECT job, step, data, usage FROM old_answers;
DROP TABLE old_answers;
ALTER TABLE conversations RENAME TO old_conversations;
CREATE TABLE conversations (
    job INTEGER NOT NULL REFERENCES jobs (id),
    part INTEGER NOT NULL DEFAULT 0,
    data TEXT NOT NULL,
    PRIMARY KEY (job, part)
) STRICT;
INSERT INTO conversations (job, data) SELECT job, data FROM old_conversations;
DROP TABLE old_conversations;
-- Whether the review uses the Batch API. Only then its parts have a time and a number of attempts of their own.
ALTER TABLE whole_reviews ADD COLUMN batch INTEGER NOT NULL DEFAULT 0;
-- When it should be finished, NULL: whenever the batches are.
ALTER TABLE whole_reviews ADD COLUMN finish_by REAL;
ALTER TABLE parts ADD COLUMN begun INTEGER NOT NULL DEFAULT 0;
ALTER TABLE parts ADD COLUMN ready_at REAL NOT NULL DEFAULT 0;
ALTER TABLE parts ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
""", """
-- Where the change begins, only of a job that ended because not a single file was new since the last review.
ALTER TABLE jobs ADD COLUMN base TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN unread TEXT;
""", """
-- The access token that asked for it, whose budget pays. Empty: none.
ALTER TABLE jobs ADD COLUMN token TEXT NOT NULL DEFAULT '';
ALTER TABLE spending ADD COLUMN token TEXT NOT NULL DEFAULT '';
-- What programs have asked for over the API and the MCP server, and what has become of it.
CREATE TABLE actions (
    number INTEGER PRIMARY KEY,
    id TEXT NOT NULL UNIQUE,
    token TEXT NOT NULL,
    way TEXT NOT NULL,
    at REAL NOT NULL,
    state TEXT NOT NULL DEFAULT 'running',
    answer TEXT NOT NULL DEFAULT '',
    job INTEGER
) STRICT;
""", """
-- The job whose review of the whole repository ended early and goes on in this one, with the parts that were left.
ALTER TABLE whole_reviews ADD COLUMN continues INTEGER REFERENCES jobs (id);
""")
VERSION = len(_SCHEMAS)

#: ``before`` marks pull requests that were open when the service saw the repository first.
#: ``offered`` is the review of a whole repository that nobody has confirmed yet.
#: ``batch`` waits for the Batch API and is never replaced by a newer job.
STATES = ("before", "offered", "waiting", "running", "batch", "done", "skipped", "refused", "superseded", "failed")

#: What ``hurry`` can go on with.
_HAS_BEGUN = ("(batch_since IS NOT NULL AND state IN ('batch', 'running') "
              "OR state = 'waiting' AND EXISTS (SELECT 1 FROM answers WHERE job = jobs.id))")
# A review in batches keeps its state, so that no newer job replaces it.
_WAITING = "CASE WHEN batch_since IS NULL THEN 'waiting' ELSE 'batch' END"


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
    author_group: str  # empty if a person asked for the review
    marker: str  # separates foreign text in the prompts, the same for the whole review
    estimate: float
    batch_since: float | None  # start of a review with the Batch API
    deep: bool  # with the better model, and the whole change again
    comment: int | None  # comment with the command that asked for it, the cost counts for that command
    base: str  # merge base, only if not a single file was new since the last review
    unread: str | None  # JSON, the changed files that the review leaves out
    token: str  # access token that asked for it, whose budget pays


@dataclass(frozen=True)
class Run:
    """What one command or automatic review cost with one model."""

    command: str
    author: str
    number: int  # of the comment, or of the job if there is none
    model: str | None
    dollars: float


#: Reason of a job that waits until its pull request has no merge conflict any more.
CONFLICT = "merge conflict with the target branch"


def can_start_now(job: Mapping[str, Any], now: float) -> bool:
    """Whether the review of a pull request waits so that a person can start it at once: for further pushes, for the end
    of a merge conflict, for the next attempt or for the Batch API.

    One that a person asked for already comes as soon as it can, and only ``force`` helps against a limit.
    ``job`` has the fields of ``Job``.

    @relation(REV-072, scope=function)
    """
    if job["requested"] or not job["number"]:
        return False
    if job["batch_since"] is not None:
        return job["state"] in ("batch", "running")
    if job["state"] == "waiting" and job["reason"] == CONFLICT:
        return True  # also while it is about to look again
    return job["state"] == "waiting" and job["ready_at"] > now and (not job["reason"] or waits_for_attempt(job))


def waits_for_attempt(job: Mapping[str, Any]) -> bool:
    """Whether a waiting job has failed and waits for its next attempt, and not for a limit or the end of a merge conflict."""
    return job["attempts"] > 0 and job["reason"] != CONFLICT and not job["reason"].startswith(LIMIT)


def plain(reason: str) -> str:
    """The reason of a job as people read it, without the mark for limits."""
    return reason.removeprefix(LIMIT)


class StoreError(Exception):
    """The database cannot be used. The text is for the log, it can name files."""


#: The same for people who ask from outside.
UNUSABLE = "The database cannot be used. The service may not have run yet, or has another version. See the log."


def _copy_at_rest(path: Path) -> bytes:
    """The database if nobody has it open, else nothing.

    SQLite needs the file "-wal" to read it, and cannot create one without write access.
    The copy only counts if nobody began to write while it was made.
    """
    log = path.with_name(path.name + "-wal")
    try:
        before = path.stat()
        if log.exists():
            return b""
        data = path.read_bytes()
        after = path.stat()
    except OSError:
        return b""
    if log.exists() or (before.st_mtime_ns, before.st_size) != (after.st_mtime_ns, after.st_size):
        return b""
    # Bytes 18 and 19 say that there is a WAL file, which a database in memory cannot have.
    return data[:18] + b"\1\1" + data[20:] if len(data) >= 100 else b""


class Store:
    """One connection. Every thread needs its own."""

    def __init__(self, path: Path) -> None:
        """@relation(REV-021, scope=function)"""
        try:
            self._db = sqlite3.connect(path, isolation_level=None, timeout=30)
            self._db.row_factory = sqlite3.Row
            self._db.execute("PRAGMA journal_mode = WAL")
            self._db.execute("PRAGMA foreign_keys = ON")
            with self._transaction():
                version = self._db.execute("PRAGMA user_version").fetchone()[0]
                if version > VERSION:
                    raise StoreError(f"{path} was written by a newer version (schema {version}, known {VERSION})")
                for schema in _SCHEMAS[version:]:
                    for statement in schema.split(";\n"):
                        self._db.execute(statement)
                self._db.execute(f"PRAGMA user_version = {VERSION}")
        except sqlite3.Error as error:
            raise StoreError(f"{path}: {error}") from error

    @classmethod
    def reading(cls, path: Path) -> Store:
        """A connection that cannot change anything, also on a disk without write access."""
        store = cls.__new__(cls)
        try:
            if copy := _copy_at_rest(path):
                store._db = sqlite3.connect(":memory:", isolation_level=None)
                store._db.deserialize(copy)
            else:
                store._db = sqlite3.connect(f"{path.absolute().as_uri()}?mode=ro", uri=True, isolation_level=None,
                                            timeout=5)
            store._db.row_factory = sqlite3.Row
            version = store._db.execute("PRAGMA user_version").fetchone()[0]
        except sqlite3.Error as error:
            raise StoreError(f"the database is not readable, the service may not have run yet: {error}") from error
        if version != VERSION:
            store.close()
            raise StoreError(f"the database has schema {version}, this version needs {VERSION}")
        return store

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
        self._db.execute("INSERT OR IGNORE INTO repositories (name, first_seen) VALUES (?, ?)", (repository, now))

    def leave(self, repository: str, reason: str) -> bool:
        """Ends what has not begun. ``True``: nothing else is open either."""
        with self._transaction():
            self._db.execute(
                "UPDATE jobs SET state = 'skipped', reason = ? WHERE repository = ? AND number > 0 AND state = 'waiting' "
                "AND NOT EXISTS (SELECT 1 FROM answers WHERE job = jobs.id)", (reason, repository))
            return self._db.execute(
                "SELECT 1 FROM jobs LEFT JOIN posts ON posts.job = jobs.id WHERE repository = ? "
                "AND (jobs.state IN ('waiting', 'running', 'batch') OR posts.state = 'waiting')",
                (repository,)).fetchone() is None

    def forget_repository(self, repository: str) -> None:
        """The next look then counts as the first one."""
        self._db.execute("DELETE FROM repositories WHERE name = ?", (repository,))

    # Commands in comments --------------------------------------------------

    def comments_until(self, repository: str) -> str:
        row = self._db.execute("SELECT comments_until FROM repositories WHERE name = ?", (repository,)).fetchone()
        return row["comments_until"] if row else ""

    def set_comments_until(self, repository: str, until: str) -> None:
        self._db.execute("UPDATE repositories SET comments_until = ? WHERE name = ?", (until, repository))

    def is_done(self, comment: int) -> bool:
        return self._db.execute("SELECT 1 FROM commands WHERE comment = ?", (comment,)).fetchone() is not None

    def finish_command(self, comment: int, repository: str, number: int, answer: str, now: float,
                       command: str = "", author: str = "") -> None:
        """``command`` and ``author`` only if the command was carried out."""
        with self._transaction():
            self._db.execute("INSERT OR IGNORE INTO commands (comment, repository, at, command, author) "
                             "VALUES (?, ?, ?, ?, ?)", (comment, repository, now, command, author))
            if answer:
                self.add_note(repository, number, answer, now)

    def add_note(self, repository: str, number: int, text: str, now: float) -> None:
        """The hidden first line shows whether the answer already stands in the pull request."""
        text = f"{NOTE_MARK}{secrets.token_hex(8)} -->\n{text}"
        self._db.execute("INSERT INTO notes (repository, number, text, ready_at) VALUES (?, ?, ?, ?)",
                         (repository, number, text, now))

    def mark_told(self, job: Job, kind: str) -> bool:
        """Remembers this kind of note until the next review. Gives ``False`` if it was told before."""
        return self._db.execute("INSERT OR IGNORE INTO told VALUES (?, ?, ?)",
                                (job.repository, job.number, kind)).rowcount > 0

    def forget_told(self, repository: str, number: int) -> None:
        self._db.execute("DELETE FROM told WHERE repository = ? AND number = ?", (repository, number))

    def next_note(self, now: float) -> sqlite3.Row | None:
        return self._db.execute("SELECT * FROM notes WHERE ready_at <= ? ORDER BY id LIMIT 1", (now,)).fetchone()

    def postpone_note(self, note: int, ready_at: float) -> None:
        self._db.execute("UPDATE notes SET ready_at = ?, attempts = attempts + 1 WHERE id = ?", (ready_at, note))

    def remove_note(self, note: int) -> None:
        self._db.execute("DELETE FROM notes WHERE id = ?", (note,))

    def sign_of_life(self, name: str, now: float) -> None:
        self._db.execute("INSERT OR REPLACE INTO signs_of_life VALUES (?, ?)", (name, now))

    def last_sign_of_life(self, name: str) -> float | None:
        row = self._db.execute("SELECT at FROM signs_of_life WHERE name = ?", (name,)).fetchone()
        return row and row["at"]

    def is_alive(self, now: float, poll_seconds: float) -> bool:
        """Whether the service has asked GitHub recently."""
        last = self.last_sign_of_life("poll")
        return last is not None and now - last <= SILENCE + poll_seconds

    # Jobs ----------------------------------------------------------------

    def add_job(
        self, repository: str, number: int, head: str, target: str, title: str, description: str, *,
        now: float, ready_at: float, state: str = "waiting", reason: str = "", requested: bool = False,
        force: bool = False, author_group: str = "", deep: bool = False, comment: int | None = None,
        token: str = "",
    ) -> int | None:
        """Adds a job and replaces waiting ones of the same pull request.

        One that is skipped replaces no review that has begun and only waits for its next attempt.

        Returns ``None`` if this commit already has a job that nobody asked to repeat.

        @relation(REV-022, scope=function)
        """
        with self._transaction():
            if not requested and self._db.execute(
                "SELECT 1 FROM jobs WHERE repository = ? AND number = ? AND head = ?", (repository, number, head)
            ).fetchone():
                return None
            self._db.execute(
                "UPDATE jobs SET state = 'superseded', reason = 'a newer job replaced it' "
                "WHERE repository = ? AND number = ? AND state = 'waiting' "
                "AND (? != 'skipped' OR NOT EXISTS (SELECT 1 FROM answers WHERE job = jobs.id))", (repository, number, state))
            return self._db.execute(
                "INSERT INTO jobs (repository, number, head, target, title, description, requested, force, state, "
                "reason, created, ready_at, author_group, deep, comment, token) "
                "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
                (repository, number, head, target, title, description, requested, force, state, reason, now, ready_at,
                 author_group, deep, comment, token),
            ).lastrowid

    def latest_job(self, repository: str, number: int) -> Job | None:
        return self._job("WHERE repository = ? AND number = ? ORDER BY id DESC LIMIT 1", repository, number)

    def has_job(self, repository: str, number: int, head: str) -> bool:
        return self._db.execute("SELECT 1 FROM jobs WHERE repository = ? AND number = ? AND head = ?",
                                (repository, number, head)).fetchone() is not None

    def job(self, number: int) -> Job | None:
        return self._job("WHERE id = ?", number)

    def jobs(self, limit: int = 50) -> list[Job]:
        rows = self._db.execute("SELECT * FROM jobs WHERE state != 'before' ORDER BY id DESC LIMIT ?", (limit,))
        return [_job(row) for row in rows]

    def queue(self) -> list[Job]:
        """What runs or waits, in the order in which it will probably start."""
        rows = self._db.execute(
            "SELECT * FROM jobs WHERE state IN ('running', 'waiting', 'batch') "
            "ORDER BY state != 'running', ready_at, id LIMIT 200")
        return [_job(row) for row in rows]

    def finished(self, limit: int, before: int | None = None, among: Collection[str] | None = None,
                 pull: int | None = None) -> list[sqlite3.Row]:
        """Jobs that ended, the newest first, only with an ID below ``before``, in the repositories ``among`` and of the
        pull request ``pull``. ``None``: of all.
        """
        return self._db.execute(
            "SELECT jobs.id, repository, number, title, state, reason, lines, COALESCE(at, created) AS at, "
            "(SELECT TOTAL(dollars) FROM spending WHERE job = jobs.id) AS dollars, "
            "json_extract(data, '$.verdict') AS verdict, json_array_length(data, '$.findings') AS findings "
            "FROM jobs LEFT JOIN reviews ON reviews.job = jobs.id "
            "WHERE state NOT IN ('before', 'offered', 'running', 'waiting', 'batch') AND jobs.id < :before "
            "AND (:among IS NULL OR repository COLLATE NOCASE IN (SELECT value FROM json_each(:among))) "
            "AND number = COALESCE(:pull, number) ORDER BY jobs.id DESC LIMIT :limit",
            {"before": before or 2**62, "among": None if among is None else json.dumps(list(among)), "pull": pull,
             "limit": limit}).fetchall()

    def next_job(self, now: float) -> Job | None:
        """Takes the oldest job that is ready and marks it as running. Whole repositories come after pull requests."""
        with self._transaction():
            job = self._job("WHERE state IN ('waiting', 'batch') AND ready_at <= ? "
                            "ORDER BY force DESC, number = 0, id LIMIT 1", now)
            if job:
                self._db.execute("UPDATE jobs SET state = 'running' WHERE id = ?", (job.id,))
        return job

    def finish(self, job: Job, state: str, reason: str = "") -> None:
        self._db.execute("UPDATE jobs SET state = ?, reason = ? WHERE id = ?", (state, reason, job.id))

    def drop_waiting(self, repository: str, open_pulls: list[int], reason: str) -> list[Job]:
        """Ends the waiting jobs of all other pull requests and gives them.

        What a person has asked for stays, and also a review that has begun and only waits for its next attempt.

        @relation(REV-045, scope=function)
        """
        rows = self._db.execute(
            "UPDATE jobs SET state = 'skipped', reason = ? WHERE repository = ? AND state = 'waiting' AND NOT requested "
            "AND number NOT IN (SELECT value FROM json_each(?)) "
            "AND NOT EXISTS (SELECT 1 FROM answers WHERE job = jobs.id) RETURNING *",
            (reason, repository, json.dumps(open_pulls))).fetchall()
        return [_job(row) for row in rows]

    def hurry(self, job: Job, now: float, comment: int | None = None, token: str = "") -> bool:
        """A person asks for a review that has begun and waits for the Batch API or the next attempt. So the answers of
        the model that are paid already are kept. ``False`` if there is nothing to go on with.
        """
        return self._db.execute(
            "UPDATE jobs SET requested = 1, ready_at = ?, comment = ?, token = ? "  # noqa: S608 (fixed texts only)
            f"WHERE id = ? AND {_HAS_BEGUN}", (now, comment, token, job.id)).rowcount > 0

    def can_hurry(self, job: Job) -> bool:
        return self._db.execute(f"SELECT 1 FROM jobs WHERE id = ? AND {_HAS_BEGUN}", (job.id,)).fetchone() is not None  # noqa: S608 (fixed texts only)

    def bring_back(self, job: Job) -> None:
        """The order of an access token is refused. What it has replaced waits again, if nothing else has come since."""
        self._db.execute(
            "UPDATE jobs SET state = 'waiting', reason = '' WHERE state = 'superseded' AND id = (SELECT MAX(id) FROM jobs "
            "WHERE repository = :repository AND number = :number AND head = :head AND id < :id AND token = '') "
            "AND NOT EXISTS (SELECT 1 FROM jobs AS later WHERE later.repository = :repository AND later.number = :number "
            "AND later.id > jobs.id AND later.id != :id AND later.state NOT IN ('superseded', 'refused'))",
            {"repository": job.repository, "number": job.number, "head": job.head, "id": job.id})

    def shorten(self, repository: str, number: int, ready_at: float, answered: bool) -> bool:
        """Lets the automatic review of a pull request that only waits for further pushes start at ``ready_at``.

        Waits for a limit or another attempt have a reason and stay. ``True``: it still waits for longer than that.
        """
        condition = ("repository = ? AND number = ? AND state = 'waiting' AND reason = '' AND NOT requested "
                     "AND ready_at > ?")
        if answered:
            self._db.execute(f"UPDATE jobs SET ready_at = ? WHERE {condition}", (ready_at, repository, number, ready_at))  # noqa: S608 (fixed texts only)
            return False
        return self._db.execute(f"SELECT 1 FROM jobs WHERE {condition}",  # noqa: S608 (fixed texts only)
                                (repository, number, ready_at)).fetchone() is not None

    def postpone(self, job: Job, ready_at: float, reason: str, attempts: int | None = None) -> None:
        self._db.execute(
            f"UPDATE jobs SET state = {_WAITING}, ready_at = ?, reason = ?, attempts = ? WHERE id = ?",  # noqa: S608 (fixed texts only)
            (ready_at, reason, job.attempts if attempts is None else attempts, job.id))

    def renew(self, job: Job, target: str, title: str, description: str) -> Job:
        """Brings a job up to date that has waited."""
        self._db.execute("UPDATE jobs SET target = ?, title = ?, description = ? WHERE id = ?",
                         (target, title, description, job.id))
        return replace(job, target=target, title=title, description=description)

    def forget_reason(self, job: Job) -> Job:
        self._db.execute("UPDATE jobs SET reason = '' WHERE id = ?", (job.id,))
        return replace(job, reason="")

    def continue_interrupted(self) -> int:
        """Jobs that ran when the service stopped start again, with the answers they already have.

        @relation(REV-022, scope=function)
        """
        return self._db.execute(f"UPDATE jobs SET state = {_WAITING} WHERE state = 'running'").rowcount  # noqa: S608 (fixed texts only)

    # Whole repositories ----------------------------------------------------

    def offer(self, repository: str, head: str, title: str, deep: bool, parts: list[tuple[int, tuple[str, ...]]],
              left_out: list[str], estimate: float, now: float, continues: int | None = None) -> int:
        """A review of a whole repository, which starts when somebody confirms it. ``parts``: lines and files.
        ``continues``: the job that has reviewed the other parts."""
        job = self.add_job(repository, 0, head, head, title, "", now=now, ready_at=now, state="offered", requested=True,
                           deep=deep)
        assert job is not None
        with self._transaction():
            self._db.execute("UPDATE jobs SET estimate = ? WHERE id = ?", (estimate, job))
            self._db.execute("INSERT INTO whole_reviews (job, left_out, mark, continues) VALUES (?, ?, ?, ?)",
                             (job, json.dumps(left_out), secrets.token_hex(8), continues))
            self._db.executemany("INSERT INTO parts (job, number, lines, files) VALUES (?, ?, ?, ?)", [
                (job, number, lines, json.dumps(files)) for number, (lines, files) in enumerate(parts, 1)])
        return job

    def open_whole(self, repository: str) -> Job | None:
        """The review of the whole repository that is offered or not finished."""
        return self._job("WHERE repository = ? AND number = 0 AND state IN ('offered', 'waiting', 'running', 'batch') "
                         "ORDER BY id DESC LIMIT 1", repository)

    def start_whole(self, job: Job, ready_at: float, batch: bool, finish_by: float | None = None,
                    token: str = "", comment: int | None = None) -> None:
        """Somebody has confirmed the offer. The estimate then is the one for the chosen price."""
        with self._transaction():
            self._db.execute("UPDATE jobs SET state = 'waiting', ready_at = ?, estimate = estimate * ?, token = ?, "
                             "comment = ? WHERE id = ?", (ready_at, BATCH_SHARE if batch else 1, token, comment, job.id))
            self._db.execute("UPDATE whole_reviews SET batch = ?, finish_by = ? WHERE job = ?", (batch, finish_by, job.id))

    def unfinished_whole(self, repository: str) -> Job | None:
        """The last review of the whole repository with a result, if parts of it are left.

        @relation(REV-103, scope=function)
        """
        job = self._job("WHERE repository = ? AND number = 0 AND EXISTS (SELECT 1 FROM reviews WHERE job = jobs.id) "
                        "ORDER BY id DESC LIMIT 1", repository)
        return job if job and self.left_parts(job) else None

    def left_parts(self, job: Job) -> list[tuple[int, tuple[str, ...]]]:
        """Lines and files of the parts without a result."""
        return [(row["lines"], tuple(json.loads(row["files"]))) for row in self._db.execute(
            "SELECT lines, files FROM parts WHERE job = ? AND data IS NULL ORDER BY number", (job.id,))]

    def continued(self, job: Job) -> list[Job]:
        """The jobs that this one goes on with, the first one first."""
        found: list[Job] = []
        before = self.whole_result(job)
        while before and before["continues"]:
            earlier = self.job(before["continues"])
            assert earlier is not None
            found.insert(0, earlier)
            before = self.whole_result(earlier)
        return found

    def parts_of_all(self, job: Job) -> tuple[int, int]:
        """Finished parts and all parts, together with the reviews that this one goes on with."""
        count = self.parts(job)
        earlier = sum(self.parts(one)["done"] for one in self.continued(job))
        return earlier + count["done"], earlier + count["total"]

    def next_part(self, job: Job) -> sqlite3.Row | None:
        return self._db.execute("SELECT number, lines, files FROM parts WHERE job = ? AND data IS NULL AND NOT skipped "
                                "ORDER BY number LIMIT 1", (job.id,)).fetchone()

    def parts(self, job: Job) -> sqlite3.Row:
        """How many parts are ``done`` of the ``total``, how many are left (``open``), and the lines of all."""
        return self._db.execute(
            "SELECT COUNT(data) AS done, COUNT(*) AS total, TOTAL(data IS NULL AND NOT skipped) AS open, "
            "SUM(lines) AS lines FROM parts WHERE job = ?", (job.id,)).fetchone()

    def left_out(self, job: Job) -> list[str]:
        row = self._db.execute("SELECT left_out FROM whole_reviews WHERE job = ?", (job.id,)).fetchone()
        return json.loads(row["left_out"]) if row else []

    def whole_result(self, job: Job) -> sqlite3.Row:
        """Where the findings stand: ``issue``, ``advisory`` and ``refused``. Also ``mark``, ``ended``, ``batch``,
        ``finish_by`` and ``continues``."""
        return self._db.execute("SELECT issue, advisory, refused, mark, ended, batch, finish_by, continues FROM whole_reviews WHERE job = ?", (job.id,)).fetchone()

    def keep_issue(self, job: Job, issue: int) -> None:
        self._db.execute("UPDATE whole_reviews SET issue = ? WHERE job = ?", (issue, job.id))

    def keep_advisory(self, job: Job, advisory: str, refused: str) -> None:
        self._db.execute("UPDATE whole_reviews SET advisory = ?, refused = ? WHERE job = ?", (advisory, refused, job.id))

    def finished_parts(self, job: Job) -> list[dict[str, Any]]:
        return [json.loads(row["data"]) for row in self._db.execute(
            "SELECT data FROM parts WHERE job = ? AND data IS NOT NULL ORDER BY number", (job.id,))]

    def keep_part(self, job: Job, number: int, data: dict[str, Any], now: float) -> None:
        """The job waits again, so that pull requests come in between."""
        with self._transaction():
            self._db.execute("UPDATE parts SET data = ? WHERE job = ? AND number = ?", (json.dumps(data), job.id, number))
            self._db.execute("DELETE FROM answers WHERE job = ? AND part IN (0, ?)", (job.id, number))
            self.postpone(job, now, "", 0)

    def skip_parts(self, job: Job, now: float, reason: str, begun: bool = False) -> None:
        """Nothing more is begun. A part that has begun is still finished, except with ``begun``."""
        with self._transaction():
            runs = job.state == "running" or self.answer(job, 1) is not None
            part = self.next_part(job) if runs and not begun else None
            self._db.execute("UPDATE parts SET skipped = 1 WHERE job = ? AND data IS NULL AND number IS NOT ?",
                             (job.id, part and part["number"]))
            self._db.execute("UPDATE whole_reviews SET ended = ? WHERE job = ?", (reason, job.id))
            if part is None:  # otherwise it keeps the time of its next attempt
                self._db.execute("UPDATE jobs SET ready_at = ? WHERE id = ? AND state = 'waiting'", (now, job.id))

    # Parts in batches: several have begun at the same time -----------------

    def open_parts(self, job: Job) -> list[sqlite3.Row]:
        """The parts without a result, first those that have begun."""
        return self._db.execute("SELECT number, lines, files, begun, ready_at, attempts FROM parts "
                                "WHERE job = ? AND data IS NULL AND NOT skipped ORDER BY begun DESC, number",
                                (job.id,)).fetchall()

    def begin_part(self, job: Job, number: int) -> bool:
        """``False`` if somebody has stopped the review in the meantime."""
        return self._db.execute("UPDATE parts SET begun = 1 WHERE job = ? AND number = ? AND NOT skipped",
                                (job.id, number)).rowcount > 0

    def postpone_part(self, job: Job, number: int, ready_at: float) -> None:
        self._db.execute("UPDATE parts SET ready_at = ?, attempts = attempts + 1 WHERE job = ? AND number = ?",
                         (ready_at, job.id, number))

    def stop_parts(self, job: Job, now: float, reason: str, failed: int | None = None) -> None:
        """No other part is begun. Those that have begun go on, except the ``failed`` one."""
        with self._transaction():
            self._db.execute("UPDATE parts SET skipped = 1 WHERE job = ? AND data IS NULL AND (NOT begun OR number IS ?)",
                             (job.id, failed))
            self._db.execute("UPDATE whole_reviews SET ended = ? WHERE job = ? AND ended = ''", (reason, job.id))
            self._db.execute("UPDATE jobs SET ready_at = ? WHERE id = ? AND state IN ('waiting', 'batch')", (now, job.id))
            if failed is not None:
                self._drop_conversations(job, failed)

    def _drop_conversations(self, job: Job, part: int | None = None) -> None:
        """Of one part or of all. A batch that still runs is taken back, and its cost counts."""
        chosen = "job = ? AND part = COALESCE(?, part)"
        self._db.execute("INSERT OR IGNORE INTO cancelled_batches SELECT json_extract(data, '$.batch'), job "  # noqa: S608 (fixed texts only)
                         f"FROM conversations WHERE {chosen} AND json_extract(data, '$.batch') != ''", (job.id, part))
        self._db.execute(f"DELETE FROM conversations WHERE {chosen}", (job.id, part))  # noqa: S608 (fixed texts only)
        self._db.execute(f"DELETE FROM answers WHERE {chosen}", (job.id, part))  # noqa: S608 (fixed texts only)

    def abort_parts(self, job: Job, now: float, reason: str) -> None:
        """Only the finished parts stay, with or without batches. What runs just now notices that no part is open."""
        with self._transaction():
            self._db.execute("UPDATE parts SET skipped = 1 WHERE job = ? AND data IS NULL", (job.id,))
            self._db.execute("UPDATE whole_reviews SET ended = ? WHERE job = ?", (reason, job.id))
            self._db.execute("UPDATE jobs SET ready_at = ? WHERE id = ? AND state IN ('waiting', 'batch')", (now, job.id))
            self._drop_conversations(job)

    def give_up_parts(self, job: Job) -> None:
        """Whatever has begun in batches gets no result any more."""
        with self._transaction():
            self._drop_conversations(job)

    def _job(self, condition: str, *values: object) -> Job | None:
        row = self._db.execute(f"SELECT * FROM jobs {condition}", values).fetchone()  # noqa: S608 (fixed texts only)
        return _job(row) if row else None

    # Answers, cost and results -------------------------------------------

    def begin(self, job: Job, model: str, estimate: float, batch_since: float | None) -> Job:
        """Gives the job as it is then. Answers of another model do not fit to the rest of the review."""
        with self._transaction():
            if job.model != model:
                self._db.execute("DELETE FROM answers WHERE job = ?", (job.id,))
                self._db.execute("DELETE FROM conversations WHERE job = ?", (job.id,))
                self._db.execute("DELETE FROM progress WHERE job = ?", (job.id,))
                self._db.execute("UPDATE jobs SET model = ?, marker = ?, estimate = ?, batch_since = ? WHERE id = ?",
                                 (model, secrets.token_hex(8), estimate, batch_since, job.id))
            begun = self.job(job.id)
        assert begun is not None
        return begun

    def reserved(self, job: int | None = None) -> float:
        """Dollars that the reviews in batches will probably still cost, or only this one.

        Of a whole repository, only the parts that have begun count, as the limits are checked again before the others.
        """
        pulls = self._db.execute(
            "SELECT TOTAL(MAX(0, estimate - (SELECT TOTAL(dollars) FROM spending WHERE job = jobs.id))) "
            "FROM jobs WHERE state = 'batch' AND number > 0 AND jobs.id = COALESCE(?, jobs.id)", (job,)).fetchone()[0]
        return pulls + self._db.execute(
            "SELECT TOTAL(MAX(0, estimate * begun_lines / all_lines - "
            "((SELECT TOTAL(dollars) FROM spending WHERE job = jobs.id) - finished))) FROM jobs JOIN (SELECT job, "
            "SUM(lines) AS all_lines, SUM(IIF(begun AND data IS NULL AND NOT skipped, lines, 0)) AS begun_lines, "
            "TOTAL(json_extract(data, '$.cost')) AS finished FROM parts GROUP BY job) AS parts ON parts.job = jobs.id "
            "WHERE state IN ('batch', 'running') AND jobs.id = COALESCE(?, jobs.id)", (job,)).fetchone()[0]

    def conversation(self, job: Job, part: int = 0) -> str | None:
        row = self._db.execute("SELECT data FROM conversations WHERE job = ? AND part = ?", (job.id, part)).fetchone()
        return row and row["data"]

    def keep_conversation(self, job: Job, data: str | None, part: int = 0) -> None:
        if data is None:
            self._db.execute("DELETE FROM conversations WHERE job = ? AND part = ?", (job.id, part))
        else:
            self._db.execute("INSERT OR REPLACE INTO conversations VALUES (?, ?, ?)", (job.id, part, data))

    def answer(self, job: Job, step: int, part: int = 0) -> Answer | None:
        row = self._db.execute("SELECT data, usage FROM answers WHERE job = ? AND part = ? AND step = ?",
                               (job.id, part, step)).fetchone()
        return Answer(json.loads(row["data"]), Usage(**json.loads(row["usage"]))) if row else None

    def add_cancelled(self, job: Job, batch: str) -> None:
        self._db.execute("INSERT OR IGNORE INTO cancelled_batches VALUES (?, ?)", (batch, job.id))

    def cancelled(self) -> list[tuple[str, Job]]:
        rows = self._db.execute(
            "SELECT cancelled_batches.id AS batch, jobs.* FROM cancelled_batches JOIN jobs ON jobs.id = job").fetchall()
        return [(row["batch"], _job({key: row[key] for key in row.keys() if key != "batch"})) for row in rows]  # noqa: SIM118

    def remove_cancelled(self, batch: str) -> None:
        self._db.execute("DELETE FROM cancelled_batches WHERE id = ?", (batch,))

    def keep_answer(self, job: Job, step: int, answer: Answer, part: int = 0) -> None:
        with self._transaction():
            self._db.execute("INSERT OR REPLACE INTO answers VALUES (?, ?, ?, ?, ?)",
                             (job.id, part, step, json.dumps(answer.data), json.dumps(vars(answer.usage))))
            self.keep_conversation(job, None, part)

    def spend(self, job: Job, model: str, usage: Usage, now: float) -> None:
        self._db.execute("INSERT INTO spending VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", (
            now, job.id, model, usage.input, usage.output, usage.cache_write, usage.cache_read, usage.cost(model),
            job.comment, job.token))

    # Actions of access tokens ----------------------------------------------

    def begin_action(self, number: str, token: str, way: str, now: float) -> int:
        """A number for the action, 0 if it has begun before."""
        row = self._db.execute("INSERT OR IGNORE INTO actions (id, token, way, at) VALUES (?, ?, ?, ?) RETURNING number",
                               (number, token, way, now)).fetchone()
        return row["number"] if row else 0

    def way_of_action(self, number: int) -> str:
        """API or MCP server, by the number of ``begin_action``."""
        row = self._db.execute("SELECT way FROM actions WHERE number = ?", (number,)).fetchone()
        return row["way"] if row else ""

    def finish_action(self, number: str, state: str, answer: str, job: int | None = None) -> None:
        """What has a result keeps it."""
        self._db.execute("UPDATE actions SET state = ?, answer = ?, job = ? WHERE id = ? AND state = 'running'",
                         (state, answer, job, number))

    def action(self, number: str, token: str) -> sqlite3.Row | None:
        """Only of this token."""
        return self._db.execute("SELECT * FROM actions WHERE id = ? AND token = ?", (number, token)).fetchone()

    def token_spent(self, token: str, since: float) -> float:
        """What a token has cost, also for jobs that somebody else asked for before or after it."""
        return self._db.execute("SELECT TOTAL(dollars) FROM spending WHERE token = ? AND at >= ?",
                                (token, since)).fetchone()[0]

    def token_reserved(self, token: str, besides: int) -> float:
        """What the open jobs of a token will probably still cost, without the job ``besides``."""
        return self._db.execute(
            "SELECT TOTAL(MAX(0, estimate - (SELECT TOTAL(dollars) FROM spending WHERE job = jobs.id))) FROM jobs "
            "WHERE token = ? AND id != ? AND state IN ('waiting', 'running', 'batch')", (token, besides)).fetchone()[0]

    def cost(self, job: Job) -> float:
        """What a job has cost so far."""
        return self._db.execute("SELECT TOTAL(dollars) FROM spending WHERE job = ?", (job.id,)).fetchone()[0]

    def spent(self) -> list[tuple[float, float]]:
        return [(row["at"], row["dollars"]) for row in self._db.execute("SELECT at, dollars FROM spending ORDER BY at")]

    def spending(self, since: float) -> list[sqlite3.Row]:
        """Every call with its repository. ``read`` counts all input tokens."""
        return self._db.execute(
            "SELECT at, repository, spending.model, input + cache_write + cache_read AS read, output, dollars "
            "FROM spending JOIN jobs ON jobs.id = job WHERE at >= ? ORDER BY at", (since,)).fetchall()

    def totals(self, since: float) -> dict[str, sqlite3.Row]:
        """Reviews and cost of every repository. ``recent`` is the cost from ``since`` on."""
        rows = self._db.execute(
            "SELECT repository, COUNT(reviews.job) AS reviews, COUNT(DISTINCT IIF(reviews.job AND number, number, NULL)) AS pulls, "
            "TOTAL(cost.dollars) AS dollars, TOTAL(cost.recent) AS recent "
            "FROM jobs LEFT JOIN reviews ON reviews.job = jobs.id LEFT JOIN "
            "(SELECT job, SUM(dollars) AS dollars, SUM(IIF(at >= ?, dollars, 0)) AS recent FROM spending GROUP BY job) "
            "AS cost ON cost.job = jobs.id GROUP BY repository", (since,))
        return {row["repository"]: row for row in rows}

    def runs(self, repository: str) -> list[Run]:
        """What ran in a repository, one row per run and model, which is ``None`` if it needed none.

        ``command`` is empty for automatic reviews, and ``whole`` or ``whole deep`` for those of the whole repository.
        ``author`` is empty for them, and if nobody is recorded.

        @relation(REV-048, scope=function)
        """
        rows = self._db.execute(
            "SELECT command, author, commands.comment AS run, 0 AS asked, 0 AS deep, 0 AS force, model, TOTAL(dollars) AS dollars "
            "FROM commands LEFT JOIN spending ON spending.comment = commands.comment "
            "WHERE repository = :name AND command != '' GROUP BY commands.comment, model "
            # What began by itself has a group or batches, also if a person has asked for it since then.
            "UNION ALL SELECT IIF(number, '', 'whole' || IIF(deep, ' deep', '')), '', jobs.id, "
            "number AND requested AND author_group = '' AND batch_since IS NULL, deep, force, spending.model, "
            "TOTAL(dollars) FROM spending JOIN jobs ON jobs.id = job "
            "WHERE repository = :name AND spending.comment IS NULL GROUP BY jobs.id, spending.model",
            {"name": repository})
        return [Run(str(Command("review", bool(row["deep"]), bool(row["force"]))) if row["asked"] else row["command"],
                    row["author"], row["run"], row["model"], row["dollars"]) for row in rows]

    def keep_review(self, job: Job, model: str, lines: int, dollars: float, data: dict[str, Any], text: str,
                    now: float, publish: bool = False) -> None:
        with self._transaction():
            if publish:
                self.add_post(job.id, now, job.comment)
            self._db.execute("INSERT OR REPLACE INTO reviews VALUES (?, ?, ?, ?, ?, ?, ?)", (
                job.id, now, model, lines, dollars, json.dumps(data), text.encode("utf-8", "backslashreplace").decode()))
            self._db.execute("UPDATE jobs SET state = 'done', reason = '' WHERE id = ?", (job.id,))
            self._db.execute("DELETE FROM answers WHERE job = ?", (job.id,))
            self.forget_told(job.repository, job.number)

    def review(self, job: int) -> sqlite3.Row | None:
        return self._db.execute("SELECT * FROM reviews WHERE job = ?", (job,)).fetchone()

    def earlier_review(self, job: Job) -> sqlite3.Row | None:
        """The last review of the same pull request before this job."""
        return self._db.execute(
            "SELECT reviews.*, unread FROM reviews JOIN jobs ON jobs.id = job WHERE repository = ? AND number = ? "
            "AND jobs.id < ? ORDER BY jobs.id DESC LIMIT 1", (job.repository, job.number, job.id)).fetchone()

    def earlier_fixed(self, job: Job) -> list[tuple[str, dict[str, Any]]]:
        """Commit and finding of everything that earlier reviews of the pull request found fixed, the newest first."""
        rows = self._db.execute(
            "SELECT jobs.head, value FROM reviews JOIN jobs ON jobs.id = job, json_each(data, '$.fixed') "
            "WHERE repository = ? AND number = ? AND jobs.id < ? ORDER BY jobs.id DESC",
            (job.repository, job.number, job.id))
        return [(row["head"], json.loads(row["value"])) for row in rows]

    # Writing to the platform ----------------------------------------------

    def last_review(self, repository: str, number: int) -> int | None:
        row = self._db.execute("SELECT MAX(jobs.id) AS id FROM reviews JOIN jobs ON jobs.id = job "
                               "WHERE repository = ? AND number = ?", (repository, number)).fetchone()
        return row["id"]

    def forget_guide(self, job: int) -> None:
        """The next attempt to write asks the model again, also if the review did not need it."""
        self._db.execute("UPDATE posts SET guide = '' WHERE job = ?", (job,))

    def add_post(self, job: int, now: float, comment: int | None = None) -> None:
        """Also for a second attempt. If the model has given a guide, it is kept."""
        self._db.execute(
            "INSERT INTO posts (job, ready_at, comment) VALUES (?, ?, ?) ON CONFLICT (job) DO UPDATE "
            "SET state = 'waiting', reason = '', attempts = 0, ready_at = excluded.ready_at, "
            "comment = excluded.comment, guide = NULLIF(guide, 'null')", (job, now, comment))

    def next_post(self, now: float) -> sqlite3.Row | None:
        """It stays the next one until it is finished or postponed, also after a restart."""
        return self._db.execute(
            "SELECT * FROM posts WHERE state = 'waiting' AND ready_at <= ? ORDER BY job LIMIT 1", (now,)).fetchone()

    def post(self, job: int) -> sqlite3.Row | None:
        return self._db.execute("SELECT * FROM posts WHERE job = ?", (job,)).fetchone()

    def is_written(self, job: int) -> bool:
        """Whether the review stands in the pull request, also while it waits to be written again. See ``last_written``."""
        post = self.post(job)
        return post is not None and (post["state"] == "done" or bool(post["verdict"]))

    def has_newer_post(self, job: Job) -> bool:
        return self._db.execute(
            "SELECT 1 FROM posts JOIN jobs ON jobs.id = job WHERE repository = ? AND number = ? AND jobs.id > ?",
            (job.repository, job.number, job.id)).fetchone() is not None

    def last_written(self, job: Job) -> int:
        """The last review before this one that stands in the pull request, or 0.

        With a result it was written, also if it should have been written again when a newer one came.
        """
        return self._db.execute(
            "SELECT COALESCE(MAX(jobs.id), 0) FROM posts JOIN jobs ON jobs.id = job "
            "WHERE repository = ? AND number = ? AND jobs.id < ? AND (posts.state = 'done' OR verdict <> '')",
            (job.repository, job.number, job.id)).fetchone()[0]

    def keep_guide(self, job: Job, guide: dict[str, Any] | None) -> None:
        """``None``: the model gave no answer, and the next attempts do not ask it again."""
        self._db.execute("UPDATE posts SET guide = ? WHERE job = ?", (json.dumps(guide), job.id))

    def keep_verdict(self, job: Job, verdict: str, pending: int) -> None:
        self._db.execute("UPDATE posts SET verdict = ?, pending = ? WHERE job = ?", (verdict, pending, job.id))

    def keep_conversations(self, job: Job, closed: dict[str, bool]) -> None:
        self._db.execute("UPDATE posts SET conversations = ? WHERE job = ?", (json.dumps(closed), job.id))

    def renew_post(self, job: int, now: float) -> None:
        """Writes the lists again. Unlike ``add_post``, this never asks a model."""
        self._db.execute("UPDATE posts SET state = 'waiting', reason = '', attempts = 0, ready_at = ? WHERE job = ?",
                         (now, job))

    def last_list(self, repository: str, number: int) -> sqlite3.Row | None:
        """The newest list of findings of a pull request: ``job`` and ``conversations``. ``None``: it has none,
        or it is written just now."""
        row = self._db.execute(
            "SELECT job, posts.state, conversations, json_array_length(reviews.data, '$.findings') AS findings "
            "FROM posts JOIN jobs ON jobs.id = posts.job JOIN reviews USING (job) "
            "WHERE repository = ? AND number = ? ORDER BY posts.job DESC LIMIT 1", (repository, number)).fetchone()
        return row if row and row["state"] == "done" and row["findings"] else None

    def keep_base(self, job: Job, base: str) -> None:
        """Not a single file of the change is new since the last review, so that one also holds for this commit."""
        self._db.execute("UPDATE jobs SET base = ? WHERE id = ?", (base, job.id))

    def keep_unread(self, job: Job, paths: list[str]) -> None:
        self._db.execute("UPDATE jobs SET unread = ? WHERE id = ?", (json.dumps(paths), job.id))

    def written_review(self, repository: str, number: int, head: str) -> dict[str, Any] | None:
        """What an approval of the commit ``head`` has to know of the newest review of the pull request.

        ``base`` is empty if the review does not hold for this commit, or if it is not known whether it has left out files.
        ``unread``: these files. ``busy``: another review is to come.
        """
        busy = self._db.execute("SELECT 1 FROM jobs WHERE repository = ? AND number = ? AND state IN "
                                "('waiting', 'running', 'batch')", (repository, number)).fetchone() is not None
        row = self._db.execute(
            "SELECT jobs.id, head, posts.state, verdict, pending, unread, json_extract(reviews.data, '$.base') AS base "
            "FROM posts JOIN jobs ON jobs.id = posts.job JOIN reviews USING (job) "
            "WHERE repository = ? AND number = ? ORDER BY posts.job DESC LIMIT 1", (repository, number)).fetchone()
        if row is None:
            return {"base": "", "busy": True} if busy else None  # the first one is to come
        base, unread = (row["base"] if row["head"] == head and row["unread"] is not None else ""), row["unread"]
        if not base and (same := self._db.execute(
                "SELECT base, unread FROM jobs WHERE repository = ? AND number = ? AND head = ? AND id > ? AND state = 'skipped' "
                "AND base <> '' ORDER BY id DESC LIMIT 1", (repository, number, head, row["id"])).fetchone()):
            base, unread = same["base"], same["unread"]
        return dict(row) | {"base": base, "unread": json.loads(unread or "[]"), "busy": busy}

    def is_list_waiting(self, repository: str, number: int) -> bool:
        """Whether the newest list of findings of a pull request is still to be written."""
        row = self._db.execute("SELECT posts.state FROM posts JOIN jobs ON jobs.id = job "
                               "WHERE repository = ? AND number = ? ORDER BY job DESC LIMIT 1", (repository, number)).fetchone()
        return row is not None and row["state"] == "waiting"

    def checks(self, repository: str) -> list[sqlite3.Row]:
        """Jobs that have an entry among the checks or should get one, the oldest first.

        Those that ended without one stay without it, or an update of the service would add many old ones.
        """
        return self._db.execute(
            "SELECT jobs.id, number, head, deep, requested, batch_since, jobs.state, jobs.reason, jobs.attempts, jobs.ready_at, "
            "posts.state AS post, verdict, pending, run, shown, progress.data AS progress FROM jobs LEFT JOIN progress ON progress.job = jobs.id LEFT JOIN posts ON posts.job = jobs.id LEFT JOIN checks ON checks.job = jobs.id "
            "WHERE repository = ? AND number > 0 AND (run > 0 OR run IS NULL AND (jobs.state IN ('waiting', 'running', 'batch') "
            "OR jobs.state = 'done' AND posts.state = 'waiting' AND verdict = '')) ORDER BY jobs.id",
            (repository,)).fetchall()

    def keep_progress(self, job: Job, progress: Progress) -> None:
        """A review that goes on after a pause runs through its earlier steps again. That is no step back."""
        self._db.execute(
            "INSERT INTO progress VALUES (?, ?) ON CONFLICT (job) DO UPDATE SET data = excluded.data "
            "WHERE json_extract(data, '$.steps') <> json_extract(excluded.data, '$.steps') "
            "OR json_extract(data, '$.done') <= json_extract(excluded.data, '$.done')", (job.id, json.dumps(vars(progress))))

    def keep_check(self, job: int, run: int, shown: str) -> None:
        self._db.execute("INSERT OR REPLACE INTO checks VALUES (?, ?, ?)", (job, run, shown))

    def texts(self, language: str) -> dict[str, str]:
        return {row["text"]: row["translation"] for row in self._db.execute(
            "SELECT text, translation FROM texts WHERE language = ?", (language.lower(),))}

    def keep_texts(self, language: str, translated: dict[str, str]) -> None:
        with self._transaction():
            self._db.executemany("INSERT OR REPLACE INTO texts VALUES (?, ?, ?)",
                                 [(language.lower(), *pair) for pair in translated.items()])

    def finish_post(self, job: int, state: str, reason: str = "") -> None:
        self._db.execute("UPDATE posts SET state = ?, reason = ? WHERE job = ?", (state, reason, job))

    def postpone_post(self, job: int, ready_at: float, reason: str) -> None:
        self._db.execute("UPDATE posts SET ready_at = ?, reason = ?, attempts = attempts + 1 WHERE job = ?",
                         (ready_at, reason, job))

    def earlier_reviews(self, model: str) -> list[tuple[int, float]]:
        """Lines and cost of the last reviews with this model, without the cheaper batches."""
        rows = self._db.execute(
            "SELECT lines, dollars FROM reviews JOIN jobs ON jobs.id = job "
            "WHERE reviews.model = ? AND batch_since IS NULL AND number > 0 ORDER BY at DESC LIMIT 20", (model,))
        return [(row["lines"], row["dollars"]) for row in rows]

    def earlier_parts(self, model: str) -> list[tuple[int, float]]:
        """Lines of the last finished parts of whole repositories with this model, and what they cost without batches."""
        rows = self._db.execute(
            "SELECT lines, json_extract(data, '$.cost') + COALESCE(json_extract(data, '$.usage.saved'), 0) AS dollars "
            "FROM parts JOIN jobs ON jobs.id = job WHERE json_extract(data, '$.model') = ? "
            "AND json_extract(data, '$.cost') > 0 ORDER BY job DESC, parts.number DESC LIMIT 40", (model,))
        return [(row["lines"], row["dollars"]) for row in rows]


def _job(row: sqlite3.Row | dict[str, Any]) -> Job:
    return Job(**{**dict(row), "requested": bool(row["requested"]), "force": bool(row["force"]), "deep": bool(row["deep"])})
