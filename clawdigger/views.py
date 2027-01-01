"""What the API and the MCP server tell, as plain data, each time for the holder of one access key.

This is the only place that decides what a key gets to see. It reads the database only through ``Store``.

@relation(REV-094, REV-096, scope=file)
"""

from __future__ import annotations

import json
from collections.abc import Mapping
from dataclasses import dataclass
from datetime import UTC, date, datetime, timedelta
from importlib.metadata import version
from typing import Any

from clawdigger import limits
from clawdigger.access import SECURITY, Key
from clawdigger.control import Control, Repositories
from clawdigger.publish import confidential
from clawdigger.settings import Settings
from clawdigger.store import Job, Store, plain

RECENT_DAYS = 30


class NotFoundError(Exception):
    """It does not exist, or this key may not see it. The answer does not tell which."""


@dataclass(frozen=True)
class Limit:
    name: str
    limit_dollars: float
    used_dollars: float
    resets_at: datetime | None


@dataclass(frozen=True)
class Waiting:
    """A review that runs or waits. ``pull_request`` is null for a whole repository."""

    id: int
    repository: str
    pull_request: int | None
    title: str
    state: str
    reason: str
    next_step_at: datetime
    deep: bool


@dataclass(frozen=True)
class Status:
    """``limits`` count for the whole server, also for repositories that this key may not see."""

    version: str
    service_alive: bool
    service_last_active: datetime | None
    limits: list[Limit]
    queue: list[Waiting]


@dataclass(frozen=True)
class RepositoryState:
    name: str
    active: bool
    paused_since: datetime | None
    writes_on_github: bool
    reviews: int
    dollars: float
    dollars_last_30_days: float


@dataclass(frozen=True)
class ReviewSummary:
    """``findings`` is null without a result, and if the number would tell about confidential findings."""

    id: int
    repository: str
    pull_request: int | None
    title: str
    state: str
    reason: str
    verdict: str | None
    findings: int | None
    lines: int | None
    dollars: float
    at: datetime


@dataclass(frozen=True)
class Reviews:
    """The newest first. ``next_before`` is the value of ``before`` for the next page, null on the last one."""

    reviews: list[ReviewSummary]
    next_before: int | None


@dataclass(frozen=True)
class Finding:
    """``kind`` is ``defect`` or ``clean_code``. ``reason`` says why it is fixed or was left out, otherwise it is empty."""

    kind: str
    severity: str
    title: str
    text: str
    path: str
    line: int
    rule: str
    confidential: bool
    reason: str


@dataclass(frozen=True)
class Message:
    path: str
    line: int
    rule: str
    text: str


@dataclass(frozen=True)
class Analyser:
    """``messages`` is null if this key may not read confidential findings. Nobody has judged the messages, and a harmless
    rule can describe a security hole in plain words.
    """

    name: str
    state: str
    files: int
    messages: list[Message] | None


@dataclass(frozen=True)
class Parts:
    done: int
    total: int


@dataclass(frozen=True)
class ReviewDetails:
    """``files_left_out`` were not reviewed, because they are too large.

    ``confidential_left_out``: there are findings that could be security holes, and this key may not read them.
    """

    id: int
    repository: str
    pull_request: int | None
    title: str
    commit: str
    state: str
    reason: str
    deep: bool
    created: datetime
    dollars: float
    web_page: str | None
    verdict: str | None
    model: str | None
    lines: int | None
    finished: datetime | None
    parts: Parts | None
    findings: list[Finding]
    fixed: list[Finding]
    dropped: list[Finding]
    analysers: list[Analyser]
    files_left_out: list[str]
    confidential_left_out: bool


@dataclass(frozen=True)
class DayCost:
    day: date
    dollars: float


@dataclass(frozen=True)
class ModelCost:
    repository: str
    model: str
    calls: int
    input_tokens: int
    output_tokens: int
    dollars: float


@dataclass(frozen=True)
class Consumption:
    days: list[DayCost]
    models: list[ModelCost]
    dollars: float


class Views:
    """Answers one request."""

    def __init__(self, settings: Settings, store: Store, key: Key, now: float) -> None:
        self._settings, self._store, self._key, self._now = settings, store, key, now
        self._control = Control(settings.control)
        self._repositories = Repositories(settings, self._control)

    def status(self) -> Status:
        last = self._store.last_sign_of_life("poll")
        return Status(
            version("clawdigger"), self._store.is_alive(self._now, self._settings.poll_seconds), _time(last),
            [Limit(window.name, window.limit, round(window.used, 4), _time(window.resets_at))
             for window in limits.windows(self._settings.limits, self._store.spent(), self._now)],
            [Waiting(job.id, job.repository, job.number or None, _clean(job.title), job.state, _clean(plain(job.reason)),
                     _at(job.ready_at), bool(job.deep))
             for job in self._store.queue() if self._key.may_see(job.repository)])

    def repositories(self) -> list[RepositoryState]:
        active = self._repositories.active()
        totals = self._store.totals(self._first_day(RECENT_DAYS))
        # Those that only the database still knows have cost something, too.
        names = dict.fromkeys((*active, *self._repositories.inactive(), *totals))
        return [RepositoryState(
            name, name in active, _time(self._control.paused_since(name)),
            name in active and self._repositories.publishes(name),
            row["reviews"] if row else 0, round(row["dollars"], 4) if row else 0.0, round(row["recent"], 4) if row else 0.0)
            for name in names if self._key.may_see(name) for row in [totals.get(name)]]

    def reviews(self, repository: str | None, pull_request: int | None, before: int | None, limit: int) -> Reviews:
        """Reviews that have ended, also without a result."""
        among = self._key.repositories if repository is None else (self._name(repository),)
        rows = self._store.finished(limit + 1, before, among, pull_request)
        found = [ReviewSummary(
            row["id"], row["repository"], row["number"] or None, _clean(row["title"]), row["state"],
            _clean(plain(row["reason"])), row["verdict"],
            row["findings"] if self._may_read_findings(row["id"], row["number"]) else None, row["lines"],
            round(row["dollars"], 4), _at(row["at"])) for row in rows[:limit]]
        return Reviews(found, found[-1].id if len(rows) > limit else None)

    def review(self, number: int) -> ReviewDetails:
        job = self._store.job(number)
        if job is None or not self._key.may_see(job.repository) or job.state == "before":
            raise NotFoundError
        row = self._store.review(number)
        data = json.loads(row["data"]) if row else {}
        read_all = self._key.may(SECURITY)
        # These stand on GitHub anyway. Of what was left out, only titles do, and of the messages only how many there are.
        written = self._may_read_findings(job.id, job.number)
        hidden = False

        def shown(items: list[tuple[dict[str, Any], str]], everything: bool) -> list[Finding]:
            nonlocal hidden
            chosen = []
            for found, reason in items:
                secret = confidential(found)
                if secret and not everything:
                    hidden = True
                else:
                    chosen.append(_finding(found, reason, secret))
            return chosen

        findings = shown([(found, "") for found in data.get("findings", [])], written)
        fixed = shown([(item["finding"], item["reason"]) for item in data.get("fixed", [])], written)
        dropped = shown([(item["finding"], item["reason"]) for item in data.get("dropped", [])], read_all)
        analysers = []
        for report in data.get("reports", []):
            hidden |= not read_all and any(map(_is_confidential, report["messages"]))
            analysers.append(Analyser(report["tool"], _clean(report["state"]), report["files"], [
                Message(_clean(message["path"]), message["line"], _clean(message["rule"]), _clean(message["text"]))
                for message in report["messages"]] if read_all else None))
        return ReviewDetails(
            job.id, job.repository, job.number or None, _clean(job.title), job.head, job.state, _clean(plain(job.reason)),
            bool(job.deep), _at(job.created), round(self._store.cost(job), 4), self._page(job), data.get("verdict"),
            row["model"] if row else None, row["lines"] if row else None, _time(row["at"]) if row else None,
            Parts(**data["parts"]) if "parts" in data else None, findings, fixed, dropped, analysers,
            [_clean(path) for path in data.get("left_out", [])], hidden)

    def consumption(self, days: int) -> Consumption:
        per_day: dict[date, float] = {}
        per_model: dict[tuple[str, str], list[float]] = {}
        for row in self._store.spending(self._first_day(days)):
            if not self._key.may_see(row["repository"]):
                continue
            day = datetime.fromtimestamp(row["at"]).date()  # in the time zone of the container, as on the web page
            per_day[day] = per_day.get(day, 0.0) + row["dollars"]
            total = per_model.setdefault((row["repository"], row["model"]), [0, 0, 0, 0.0])
            for place, value in enumerate((1, row["read"], row["output"], row["dollars"])):
                total[place] += value
        return Consumption(
            [DayCost(day, round(dollars, 4)) for day, dollars in sorted(per_day.items())],
            [ModelCost(repository, model, int(calls), int(read), int(output), round(dollars, 4))
             for (repository, model), (calls, read, output, dollars) in sorted(per_model.items())],
            round(sum(per_day.values()), 4))

    def _first_day(self, days: int) -> float:
        """When the first of so many days began, today included, in the time zone of the container as on the web page."""
        today = datetime.fromtimestamp(self._now).replace(hour=0, minute=0, second=0, microsecond=0)
        return (today - timedelta(days=days - 1)).timestamp()

    def _name(self, repository: str) -> str:
        """As the database has it, because GitHub does not care about upper and lower case."""
        for state in self.repositories():
            if state.name.lower() == repository.lower():
                return state.name
        raise NotFoundError

    def _may_read_findings(self, job: int, number: int) -> bool:
        """Also confidential ones. Without that right, it only gets them from reviews of pull requests that stand on GitHub
        anyway. The issue for a whole repository does not contain them.

        @relation(REV-096, scope=function)
        """
        return self._key.may(SECURITY) or (number != 0 and self._store.is_written(job))

    def _page(self, job: Job) -> str | None:
        return f"{self._settings.web_address}/jobs/{job.id}" if self._settings.web_address else None


def _is_confidential(message: Mapping[str, Any]) -> bool:
    """The same question for a message of an analyser. A "no" is not certain."""
    return confidential({"kind": "defect", "severity": "", "analyser": message["tool"], "rule": message["rule"],
                         "title": "", "text": message["text"]})


def _finding(found: Mapping[str, Any], reason: str, secret: bool) -> Finding:
    return Finding(found["kind"], found["severity"], _clean(found["title"]), _clean(found["text"]), _clean(found["path"]),
                   int(found["line"]), _clean(found["rule"]), secret, _clean(reason or ""))


def _clean(text: str) -> str:
    """Names of files can contain bytes that are no text."""
    return text.encode("utf-8", "backslashreplace").decode()


def _at(seconds: float) -> datetime:
    return datetime.fromtimestamp(seconds, UTC)


def _time(seconds: float | None) -> datetime | None:
    return None if seconds is None else _at(seconds)
