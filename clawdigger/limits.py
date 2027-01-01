"""Decides whether a review may start: windows of 5 hours and a week, and the month.

All times are seconds since 1970 (UTC).
"""

from __future__ import annotations

from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from statistics import median

from clawdigger.provider import PRICES
from clawdigger.settings import Limits

FIVE_HOURS = 5 * 3600.0
WEEK = 7 * 24 * 3600.0
#: Of these days, the web page and the API show the cost.
DAYS = 30
_REFERENCE = "claude-sonnet-5-6"
#: Cost of a part of a whole repository, compared to ``_formula``. Measured with 7 parts of two repositories, in batches.
_WHOLE = 0.75


def first_day(now: float, days: int = DAYS) -> float:
    """When the first of so many days began, today included, in the time zone of the container."""
    today = datetime.fromtimestamp(now).replace(hour=0, minute=0, second=0, microsecond=0)
    return (today - timedelta(days=days - 1)).timestamp()


@dataclass(frozen=True)
class Window:
    name: str
    limit: float
    used: float
    resets_at: float | None  # None: nothing was spent, the window has not begun

    @property
    def left(self) -> float:
        return max(0.0, self.limit - self.used)


@dataclass(frozen=True)
class Decision:
    """``start`` now, wait until ``ready_at``, or neither: refused."""

    start: bool
    ready_at: float | None = None
    reason: str = ""


def _rolling(name: str, limit: float, length: float, spent: Iterable[tuple[float, float]], now: float) -> Window:
    """A window begins with the first call after the previous one has ended."""
    begin, used = None, 0.0
    for at, dollars in spent:
        if begin is None or at >= begin + length:
            begin, used = at, 0.0
        used += dollars
    if begin is None or now >= begin + length:
        return Window(name, limit, 0.0, None)
    return Window(name, limit, used, begin + length)


def month_began(limits: Limits, now: float) -> datetime:
    today = datetime.fromtimestamp(now, UTC)
    begin = today.replace(day=limits.month_starts_on, hour=0, minute=0, second=0, microsecond=0)
    return begin if begin <= today else _shift(begin, -1)


def _month(limits: Limits, spent: Iterable[tuple[float, float]], now: float) -> Window:
    begin = month_began(limits, now)
    used = sum(dollars for at, dollars in spent if at >= begin.timestamp())
    return Window("month", limits.month, used, _shift(begin, 1).timestamp())


def _shift(day: datetime, months: int) -> datetime:
    number = day.year * 12 + day.month - 1 + months
    return day.replace(year=number // 12, month=number % 12 + 1)


def windows(limits: Limits, spent: Sequence[tuple[float, float]], now: float) -> list[Window]:
    """``spent`` holds time and dollars of every call, in the order of time.

    @relation(REV-013, scope=function)
    """
    return [
        _rolling("5 hours", limits.five_hours, FIVE_HOURS, spent, now),
        _rolling("week", limits.week, WEEK, spent, now),
        _month(limits, spent, now),
    ]


def decide(state: Sequence[Window], estimate: float, force: bool = False) -> Decision:
    """@relation(REV-013, REV-026, REV-027, scope=function)"""
    if force:
        return Decision(True)
    for window in state:
        if estimate > window.limit:
            return Decision(False, None, f"the estimate of {estimate:.2f} $ is above the whole limit "
                                         f"of {window.limit:.2f} $ ({window.name})")
    full = [window for window in state if estimate > window.left]
    if not full:
        return Decision(True)
    last = max(full, key=lambda window: window.resets_at or 0.0)
    return Decision(False, last.resets_at, f"{last.left:.2f} $ are left ({last.name}), "
                                           f"the estimate is {estimate:.2f} $")


def _formula(model: str, lines: int) -> float:
    """A guess from the first reviews on a server, for the time without own data.

    Most of the cost is reading the files around the change, so even a small one is not cheap.
    """
    return (0.70 + 0.0004 * lines) * PRICES[model][1] / PRICES[_REFERENCE][1]


def estimate(model: str, lines: int, earlier: Sequence[tuple[int, float]]) -> float:
    """Dollars for a review. ``earlier`` holds lines and cost of finished reviews with this model.

    @relation(REV-026, scope=function)
    """
    ratios = [cost / _formula(model, count) for count, cost in earlier if cost]  # without the model, a review costs nothing
    return _formula(model, lines) * (median(ratios) if len(ratios) >= 3 else 1.0)


def estimate_part(model: str, lines: int, earlier: Sequence[tuple[int, float]]) -> float:
    """Dollars for a part of a whole repository, without batches. ``earlier`` holds lines and cost of finished parts.

    Reviews of pull requests are no guide here: many of them only look at a small push, with fewer passes.
    The parts of a repository are added up, so that the total has to fit and not the usual part.

    @relation(REV-026, REV-052, scope=function)
    """
    share = _WHOLE
    if len(earlier) >= 3:
        share = sum(cost for _, cost in earlier) / sum(_formula(model, count) for count, _ in earlier)
    return _formula(model, lines) * share
