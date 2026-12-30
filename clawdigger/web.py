"""Web page that shows reviews, queue, consumption and limits. It changes nothing.

It runs in a process of its own that has neither keys nor write access to the
database. Titles and findings contain text of strangers, so everything goes
through ``_e`` and the page allows no scripts.

@relation(REV-040, PROP-014, scope=file)
"""

from __future__ import annotations

import ipaddress
import json
import logging
import re
import time
from collections.abc import Callable, Iterable, Sequence
from datetime import date, datetime, timedelta
from html import escape
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from importlib.resources import files
from typing import Any
from urllib.parse import parse_qs, quote, urlsplit

from clawdigger import limits
from clawdigger.settings import Settings
from clawdigger.store import Store, StoreError

log = logging.getLogger("clawdigger")

PORT = 8080
PAGE = 30  # jobs on one page
DAYS = 30  # days in the chart
#: Seconds without a sign of life after which the service counts as stuck.
SILENCE = 900

_HEADERS = {
    "Content-Security-Policy": "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'none'; "
                               "frame-ancestors 'none'",
    "X-Content-Type-Options": "nosniff",
    "Referrer-Policy": "no-referrer",
    "Cache-Control": "no-store",
}
_GERMAN = {
    "Overview": "Übersicht", "Consumption": "Verbrauch", "Limits": "Limits", "Queue": "Warteschlange",
    "Reviews": "Reviews", "Nothing is waiting.": "Nichts wartet.", "No reviews yet.": "Noch keine Reviews.",
    "5 hours": "5 Stunden", "week": "Woche", "month": "Monat", "{} of {}": "{} von {}", "resets {}": "neu ab {}",
    "not begun": "noch nicht begonnen", "Pull request": "Pull Request", "State": "Zustand", "Result": "Ergebnis",
    "Lines": "Zeilen", "Cost": "Kosten", "Date": "Datum", "Next step": "Nächster Schritt", "from {}": "ab {}",
    "Older": "Ältere", "The service last asked GitHub at {}.": "Der Dienst hat GitHub zuletzt um {} gefragt.",
    "The service does not answer. It last asked GitHub at {}.":
        "Der Dienst meldet sich nicht. Er hat GitHub zuletzt um {} gefragt.",
    "The service has not asked GitHub yet.": "Der Dienst hat GitHub noch nicht gefragt.",
    "waiting": "wartet", "running": "läuft", "batch": "in der Batch API", "done": "fertig", "skipped": "übersprungen",
    "refused": "abgelehnt", "superseded": "ersetzt", "failed": "fehlgeschlagen", "before": "vor dem Start offen",
    "No blocking finding": "Kein blockierender Befund", "Blocking findings are open": "Blockierende Befunde sind offen",
    "{} findings": "{} Befunde", "{} finding": "{} Befund", "Findings": "Befunde", "Clean code": "Clean Code",
    "None.": "Keine.", "Static analysers": "Statische Prüfer", "Analyser": "Prüfer", "Files": "Dateien",
    "Messages": "Meldungen", "ran": "gelaufen", "not installed": "nicht installiert",
    "Requirements": "Anforderungen", "Left out": "Weggelassen", "Fixed since the last review": "Seit der letzten Prüfung behoben",
    "Stands since job {}.": "Offen seit Auftrag {}.", "Reason": "Grund", "Finding": "Befund",
    "critical": "kritisch", "high": "hoch", "medium": "mittel", "low": "niedrig",
    "First reported by {}.": "Zuerst gemeldet von {}.", "Model": "Modell", "Commit": "Commit",
    "Input tokens": "Tokens Eingabe", "of them from the cache": "davon aus dem Cache",
    "Output tokens": "Tokens Ausgabe", "Cost per day, last {} days": "Kosten je Tag, letzte {} Tage",
    "Repository": "Repository", "Total": "Summe", "Day": "Tag", "This page does not exist.": "Diese Seite gibt es nicht.",
}


class Page:
    """Builds the pages for one request."""

    def __init__(self, settings: Settings, store: Store, language: str, now: float) -> None:
        self._settings, self._store, self._now = settings, store, now
        self.language = language

    def _t(self, text: str, *values: object) -> str:
        """A text of this file in the language of the reader. ``values`` are escaped."""
        shown = _GERMAN.get(text, text) if self.language == "de" else text
        return _e(shown).format(*(_e(str(value)) for value in values))

    def _number(self, value: float, digits: int = 0) -> str:
        text = f"{value:,.{digits}f}"
        return text.translate(str.maketrans(",.", ".,")) if self.language == "de" else text

    def _dollars(self, value: float) -> str:
        return f"{self._number(value, 2)} $"

    def _time(self, at: float) -> str:
        shown = datetime.fromtimestamp(at)
        if shown.date() == datetime.fromtimestamp(self._now).date():
            return f"{shown:%H:%M}"
        return f"{shown:%d.%m.%Y %H:%M}" if self.language == "de" else f"{shown:%Y-%m-%d %H:%M}"

    def html(self, title: str, body: str, refresh: bool = False) -> str:
        again = '<meta http-equiv="refresh" content="60">' if refresh else ""
        return (
            f'<!DOCTYPE html><html lang="{self.language}"><head><meta charset="utf-8">{again}'
            '<meta name="viewport" content="width=device-width, initial-scale=1">'
            f'<title>{title} - ClawDigger</title><link rel="stylesheet" href="/web.css"></head><body>'
            f'<header><strong>ClawDigger</strong><nav><a href="/">{self._t("Overview")}</a> · '
            f'<a href="/consumption">{self._t("Consumption")}</a></nav></header><main>{body}</main></body></html>')

    def missing(self) -> str:
        text = self._t("This page does not exist.")
        return self.html(text, f"<h1>{text}</h1>")

    # Overview ------------------------------------------------------------

    def overview(self, before: int | None) -> str:
        parts = [f"<h1>{self._t('Overview')}</h1>"]
        if before is None:
            parts += [self._life(), f"<h2>{self._t('Limits')}</h2>", self._limits(),
                      f"<h2>{self._t('Queue')}</h2>", self._queue()]
        parts += [f"<h2>{self._t('Reviews')}</h2>", self._reviews(before)]
        return self.html(self._t("Overview"), "".join(parts), refresh=before is None)

    def _life(self) -> str:
        last = self._store.last_sign_of_life("poll")
        if last is None:
            return f'<p class="quiet">{self._t("The service has not asked GitHub yet.")}</p>'
        if self._now - last > SILENCE + self._settings.poll_seconds:
            text = self._t("The service does not answer. It last asked GitHub at {}.", self._time(last))
            return f'<p class="bad">⚠ {text}</p>'
        return f'<p class="quiet">{self._t("The service last asked GitHub at {}.", self._time(last))}</p>'

    def _limits(self) -> str:
        cards = []
        for window in limits.windows(self._settings.limits, self._store.spent(), self._now):
            until = self._t("resets {}", self._time(window.resets_at)) if window.resets_at else self._t("not begun")
            share = 100 * min(1.0, window.used / window.limit)
            of = self._t("{} of {}", self._dollars(window.used), self._dollars(window.limit))
            cards.append(
                f'<div class="card"><div class="quiet">{self._t(window.name)}</div><div class="number">{of}</div>'
                '<svg class="meter" viewBox="0 0 100 8" preserveAspectRatio="none" aria-hidden="true">'
                f'<rect class="track" width="100" height="8"/><rect class="used" width="{share:.1f}" height="8"/></svg>'
                f'<div class="quiet">{until}</div></div>')
        return f'<div class="cards">{"".join(cards)}</div>'

    def _queue(self) -> str:
        rows = []
        for job in self._store.queue():
            when = self._t("from {}", self._time(job.ready_at)) if job.state == "waiting" else ""
            rows.append([self._pull(job.id, job.repository, job.number, job.title), self._t(job.state),
                         " · ".join(filter(None, (when, _e(job.reason))))])
        if not rows:
            return f'<p class="quiet">{self._t("Nothing is waiting.")}</p>'
        return self._table(("Pull request", "State", "Next step"), rows)

    def _reviews(self, before: int | None) -> str:
        found = self._store.finished(PAGE + 1, before)
        rows = []
        for row in found[:PAGE]:
            done = row["state"] == "done"
            result = self._t(row["state"]) + (f": {_e(row['reason'])}" if row["reason"] else "")
            if done:
                count = self._t("{} finding" if row["findings"] == 1 else "{} findings", row["findings"])
                result = f"{self._verdict(row['verdict'])}<br>{count}"
            rows.append([self._pull(row["id"], row["repository"], row["number"], row["title"]), result,
                         self._number(row["lines"]) if done else "", self._dollars(row["dollars"]) if row["dollars"] else "",
                         self._time(row["at"])])
        if not rows:
            return f'<p class="quiet">{self._t("No reviews yet.")}</p>'
        older = (f'<p><a href="/?before={found[PAGE - 1]["id"]}">{self._t("Older")}</a></p>'
                 if len(found) > PAGE else "")
        return self._table(("Pull request", "Result", "Lines", "Cost", "Date"), rows, right=(2, 3, 4)) + older

    def _verdict(self, verdict: str) -> str:
        if verdict == "clear":
            return f'<span class="good">✓ {self._t("No blocking finding")}</span>'
        return f'<span class="bad">✗ {self._t("Blocking findings are open")}</span>'

    def _pull(self, job: int, repository: str, number: int, title: str) -> str:
        return f'<a href="/jobs/{job}">{_e(repository)}#{number}</a><br>{_e(title)}'

    def _table(self, heads: Sequence[str], rows: Iterable[Sequence[str]], right: tuple[int, ...] = ()) -> str:
        def cell(tag: str, number: int, text: str) -> str:
            name = ' class="right"' if number in right else ' class="title"' if number == 0 else ""
            return f"<{tag}{name}>{text}</{tag}>"

        head = "".join(cell("th", n, self._t(text)) for n, text in enumerate(heads))
        body = "".join("<tr>" + "".join(cell("td", n, text) for n, text in enumerate(row)) + "</tr>" for row in rows)
        return f'<div class="wide"><table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table></div>'

    # One review ----------------------------------------------------------

    def job(self, number: int) -> str | None:
        job = self._store.job(number)
        if job is None:
            return None
        name = f"{_e(job.repository)}#{job.number}"
        where = f"{self._settings.url}/{quote(job.repository)}"
        parts = [f'<h1>{_e(job.title)}</h1><p><a href="{_e(where)}/pull/{job.number}">{name}</a></p>']
        review = self._store.review(number)
        if review is None:
            reason = f": {_e(job.reason)}" if job.reason else ""
            parts.append(f"<p>{self._t(job.state)}{reason}</p>")
            return self.html(name, "".join(parts), refresh=job.state in ("waiting", "running", "batch"))
        data = json.loads(review["data"])
        usage = data["usage"]
        parts += [
            f"<p>{self._verdict(data['verdict'])}</p>",
            self._facts([
                ("Cost", self._dollars(review["dollars"])), ("Lines", self._number(review["lines"])),
                ("Input tokens", self._number(usage["input"] + usage["cache_write"] + usage["cache_read"])),
                ("of them from the cache", self._number(usage["cache_read"])),
                ("Output tokens", self._number(usage["output"])), ("Model", _e(review["model"])),
                ("Commit", f"<code>{_e(job.head[:12])}</code>"), ("Date", self._time(review["at"]))]),
        ]
        blob = f"{where}/blob/{quote(job.head)}"
        for title, kind in (("Findings", "defect"), ("Clean code", "clean_code")):
            chosen = [self._finding(found, blob) for found in data["findings"] if found["kind"] == kind]
            none = f'<p class="quiet">{self._t("None.")}</p>'
            parts.append(f"<h2>{self._t(title)}</h2>" + ("".join(chosen) or none))
        if data.get("fixed"):
            rows = [[f"{_e(item['finding']['title'])}<br>{self._place(item['finding'], blob)}", _text(item["reason"])]
                    for item in data["fixed"]]
            parts.append(f"<h2>{self._t('Fixed since the last review')}</h2>" + self._table(("Finding", "Reason"), rows))
        if data.get("requirements"):
            tree = _e("\n".join(data["requirements"]))
            parts.append(f'<h2>{self._t("Requirements")}</h2><div class="wide"><pre>{tree}</pre></div>')
        if data["dropped"]:
            rows = [[f"{_e(item['finding']['title'])}<br>{self._place(item['finding'], blob)}", _text(item["reason"])]
                    for item in data["dropped"]]
            parts.append(f"<h2>{self._t('Left out')}</h2>" + self._table(("Finding", "Reason"), rows))
        parts.append(f"<h2>{self._t('Static analysers')}</h2>" + self._analysers(data["reports"], blob))
        return self.html(name, "".join(parts))

    def _facts(self, facts: Iterable[tuple[str, str]]) -> str:
        return ('<div class="wide"><table><tbody>'
                + "".join(f"<tr><th>{self._t(name)}</th><td>{value}</td></tr>" for name, value in facts)
                + "</tbody></table></div>")

    def _place(self, found: dict[str, Any], blob: str) -> str:
        path = found["path"].encode("utf-8", "surrogateescape")
        return (f'<a href="{_e(blob)}/{quote(path)}#L{int(found["line"])}">'
                f'{_e(found["path"])}:{int(found["line"])}</a>')

    def _finding(self, found: dict[str, Any], blob: str) -> str:
        level = f"{self._t(found['severity'])}: " if found["kind"] == "defect" else ""
        rule = f' <span class="quiet">{_e(found["rule"])}</span>' if found["rule"] else ""
        source = (f'<p class="quiet">{self._t("First reported by {}.", found["analyser"])}</p>'
                  if found["analyser"] else "")
        if found.get("origin"):
            source += f'<p class="quiet">{self._t("Stands since job {}.", found["origin"]["job"])}</p>'
        return (f'<div class="card finding"><h3>{level}{_text(found["title"])}</h3>'
                f'{self._place(found, blob)}{rule}<p>{_text(found["text"])}</p>{source}</div>')

    def _analysers(self, reports: list[dict[str, Any]], blob: str) -> str:
        if not reports:
            return f'<p class="quiet">{self._t("None.")}</p>'
        shown = self._table(("Analyser", "State", "Files", "Messages"), [
            [_e(report["tool"]), self._t(report["state"]) if report["state"] in _GERMAN else _e(report["state"]),
             self._number(report["files"]), self._number(len(report["messages"]))] for report in reports], right=(2, 3))
        messages = [message for report in reports for message in report["messages"]]
        if not messages:
            return shown
        return f"{shown}<h2>{self._t('Messages')}</h2>" + self._table(("Files", "Analyser", "Messages"), [
            [self._place(message, blob), f"{_e(message['tool'])}<br>{_e(message['rule'])}", _e(message["text"])]
            for message in messages])

    # Consumption ---------------------------------------------------------

    def consumption(self) -> str:
        today = datetime.fromtimestamp(self._now).date()
        days = [today - timedelta(days=back) for back in range(DAYS - 1, -1, -1)]
        per_day: dict[date, float] = dict.fromkeys(days, 0.0)
        groups: dict[tuple[str, str], list[float]] = {}
        for row in self._store.spending(self._now - (DAYS + 1) * 24 * 3600):
            day = datetime.fromtimestamp(row["at"]).date()
            if day not in per_day:
                continue
            per_day[day] += row["dollars"]
            group = groups.setdefault((row["repository"], row["model"]), [0.0, 0.0, 0.0])
            for place, value in enumerate((row["read"], row["output"], row["dollars"])):
                group[place] += value
        title = self._t("Consumption")
        rows = [[_e(repository), _e(model), self._number(read), self._number(output), self._dollars(dollars)]
                for (repository, model), (read, output, dollars) in sorted(groups.items(), key=lambda g: -g[1][2])]
        rows.append([self._t("Total"), "", *(self._number(sum(g[n] for g in groups.values())) for n in (0, 1)),
                     self._dollars(sum(per_day.values()))])
        used = [[self._day(day), self._dollars(dollars)] for day, dollars in reversed(per_day.items()) if dollars]
        return self.html(title, "".join([
            f"<h1>{title}</h1>", f"<h2>{self._t('Cost per day, last {} days', DAYS)}</h2>",
            f'<div class="wide">{self._chart(per_day)}</div>',
            f"<h2>{self._t('Repository')}</h2>",
            self._table(("Repository", "Model", "Input tokens", "Output tokens", "Cost"), rows, right=(2, 3, 4)),
            f"<h2>{self._t('Day')}</h2>" + self._table(("Day", "Cost"), used, right=(1,)) if used else ""]))

    def _day(self, day: date) -> str:
        return f"{day:%d.%m.}" if self.language == "de" else f"{day:%b} {day.day}"

    def _chart(self, per_day: dict[date, float]) -> str:
        width, height, left, top, bottom = 960, 240, 64, 16, 32
        step = _step(max(per_day.values()))
        high = step
        while high < max(per_day.values()):
            high += step
        scale = (height - top - bottom) / high
        slot = (width - left - 16) / len(per_day)
        base = height - bottom
        parts = []
        for line in range(round(high / step) + 1):
            y = base - line * step * scale
            parts.append(f'<line class="grid" x1="{left}" x2="{width - 16}" y1="{y:.1f}" y2="{y:.1f}"/>'
                         f'<text x="{left - 8}" y="{y + 4:.1f}" text-anchor="end">{self._dollars(line * step)}</text>')
        for number, (day, dollars) in enumerate(per_day.items()):
            x, tall = left + number * slot, dollars * scale
            bar = ""
            if dollars:
                wide, tall = slot - 8, max(tall, 1.0)
                round_ = min(4.0, tall)
                bar = (f'<path class="bar" d="M{x + 4:.1f} {base}v{round_ - tall:.1f}q0 {-round_:.1f} {round_:.1f} {-round_:.1f}'
                       f'h{wide - 2 * round_:.1f}q{round_:.1f} 0 {round_:.1f} {round_:.1f}V{base}z"/>')
            parts.append(f'<g><rect class="hit" x="{x:.1f}" y="{top}" width="{slot:.1f}" height="{base - top}"/>{bar}'
                         f"<title>{self._day(day)}: {self._dollars(dollars)}</title></g>")
            if (len(per_day) - 1 - number) % 7 == 0:
                parts.append(f'<text x="{x + slot / 2:.1f}" y="{height - 10}" text-anchor="middle">{self._day(day)}</text>')
        return (f'<svg class="chart" viewBox="0 0 {width} {height}" role="img" '
                f'aria-label="{self._t("Cost per day, last {} days", DAYS)}">{"".join(parts)}</svg>')


def _step(high: float) -> float:
    """A round distance between the lines, so that there are at most five."""
    step = 0.1
    for factor in (2, 2.5, 2) * 5:
        if high <= 5 * step:
            break
        step *= factor
    return step


def _e(text: str) -> str:
    return escape(text, quote=True)


def _text(text: str) -> str:
    """Text of the model. Only `code` gets a form of its own."""
    return re.sub(r"`([^`\n]+)`", r"<code>\1</code>", _e(text))


def _is_german(header: str) -> bool:
    """Whether the browser wants German before English."""
    weights: dict[str, float] = {}
    for part in header.lower().split(","):
        name, _, weight = part.partition(";")
        match = re.fullmatch(r"\s*q\s*=\s*([01](?:\.[0-9]{0,3})?)\s*", weight)
        # Without a weight it is 1. The first of equal ones wins, so a later one must be larger.
        value = float(match[1]) if match else 1.0
        language = re.split(r"[-_]", name.strip())[0]
        if language in ("de", "en") and value > weights.get(language, 0):
            weights.pop(language, None)
            weights[language] = value
    return max(weights, key=weights.__getitem__, default="en") == "de"


def _known_host(header: str, names: tuple[str, ...]) -> bool:
    """Another name would let a web page of a stranger read this one (DNS rebinding)."""
    host = urlsplit(f"//{header}").hostname or ""
    if host == "localhost" or host in names:
        return True
    try:
        ipaddress.ip_address(host)
    except ValueError:
        return False
    return True


def server(settings: Settings, address: tuple[str, int], clock: Callable[[], float] = time.time) -> ThreadingHTTPServer:
    """The server, not started yet."""
    style = files("clawdigger").joinpath("web.css").read_bytes()
    path = settings.data / "clawdigger.sqlite3"

    class Handler(BaseHTTPRequestHandler):
        timeout = 20
        server_version, sys_version = "ClawDigger", ""

        def do_GET(self) -> None:
            try:
                known = _known_host(self.headers.get("Host", ""), settings.web_names)
            except ValueError:
                known = False
            if not known:
                return self._send(HTTPStatus.FORBIDDEN, "Unknown name. Add it to web.names in clawdigger.yml, "
                                                        "or use the IP address.", "text/plain")
            if self.path == "/web.css":
                return self._send(HTTPStatus.OK, style, "text/css")
            try:
                self._send(*self._page())
            except StoreError as error:
                self._send(HTTPStatus.SERVICE_UNAVAILABLE, f"{error}", "text/plain")
            except Exception:
                log.exception("the page %r failed", self.path)
                self._send(HTTPStatus.INTERNAL_SERVER_ERROR, "This page failed. See the log.", "text/plain")

        def _page(self) -> tuple[HTTPStatus, str]:
            store = Store.reading(path)
            try:
                page = Page(settings, store, "de" if _is_german(self.headers.get("Accept-Language", "")) else "en",
                            clock())
                where = urlsplit(self.path)
                found = None
                if where.path == "/":
                    before = parse_qs(where.query).get("before", [""])[0]
                    found = page.overview(int(before) if re.fullmatch(r"[0-9]{1,15}", before) else None)
                elif where.path == "/consumption":
                    found = page.consumption()
                elif match := re.fullmatch(r"/jobs/([0-9]{1,15})", where.path):
                    found = page.job(int(match[1]))
                return (HTTPStatus.OK, found) if found else (HTTPStatus.NOT_FOUND, page.missing())
            finally:
                store.close()

        def _send(self, status: HTTPStatus, body: str | bytes, kind: str = "text/html") -> None:
            data = body if isinstance(body, bytes) else body.encode("utf-8", "backslashreplace")
            self.send_response(status)
            for name, value in _HEADERS.items():
                self.send_header(name, value)
            self.send_header("Content-Type", f"{kind}; charset=utf-8")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *_args: object) -> None:
            """No line for every request."""

    return ThreadingHTTPServer(address, Handler)
