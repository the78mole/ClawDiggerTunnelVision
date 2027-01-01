"""The web page: what it shows, and that it changes nothing but pauses and orders."""

from __future__ import annotations

import contextlib
import http.client
import os
import re
import sqlite3
import threading
import time
from collections.abc import Callable, Iterator
from datetime import datetime
from pathlib import Path
from typing import Any

import pytest
import yaml
from running import Running
from test_review import finding

from clawdigger import project, web
from clawdigger import site as web_site
from clawdigger import store as store_module
from clawdigger.limits import Window
from clawdigger.platform import PlatformError
from clawdigger.provider import Usage
from clawdigger.settings import installation
from clawdigger.store import Job, Store, StoreError

NOW = 1_800_000_000.0
DAY = 24 * 3600
EVIL = '<script>alert("x")</script>'
NEW_TAB = 'target="_blank" rel="noopener"'
OWN_SCRIPT = '<script src="/web.js" defer></script>'


def check_tabs(page: str) -> None:
    """Exactly the links to other sites open in a new tab. @relation(REV-104, scope=function)"""
    for link in re.findall(r"<a [^>]*>", page):
        assert ('href="http' in link) == (NEW_TAB in link), link


class Site:
    def __init__(self, folder: Path, newest: Callable[[], str | None] = lambda: None) -> None:
        self.path = folder / "clawdigger.sqlite3"
        self.control = folder / "control"
        self.control.mkdir()
        self.store = Store(self.path)
        settings = installation("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\n"
                                f"data: {folder}\ncontrol: {folder / 'control'}\nweb: {{names: [digger.lan]}}\n")
        self.server = Running(web_site.app(settings, lambda: NOW, newest=newest))

    def close(self) -> None:
        self.server.close()

    def get(self, path: str = "/", language: str = "en", host: str = "127.0.0.1", method: str = "GET") -> tuple[int, str]:
        connection = http.client.HTTPConnection("127.0.0.1", self.server.port, timeout=10)
        connection.request(method, path, headers={"Host": host, "Accept-Language": language})
        answer = connection.getresponse()
        self.headers = answer.headers
        page = answer.read().decode()
        check_tabs(page)
        return answer.status, page

    def send(self, body: str, path: str = "/repositories/a/b", **headers: str) -> int:
        own = f"127.0.0.1:{self.server.port}"
        connection = http.client.HTTPConnection("127.0.0.1", self.server.port, timeout=10)
        connection.request("POST", path, body, {"Host": own, "Origin": f"http://{own}"} | headers)
        answer = connection.getresponse()
        self.headers = answer.headers
        return answer.status

    def job(self, number: int = 1, state: str = "waiting", **more: Any) -> Job:
        values = {"now": NOW - 60, "ready_at": NOW + 300} | more
        job = self.store.job(self.store.add_job("a/b", number, f"{number:040}", "t", f"Title {EVIL}", "", state=state,
                                                **values) or 0)
        assert job
        return job

    def review(self, number: int = 1, *findings: dict[str, Any], at: float = NOW - 60) -> Job:
        job = self.job(number)
        usage = Usage(input=1_000_000, output=1234)
        self.store.spend(job, "claude-sonnet-5-6", usage, at)
        message = {"tool": "ruff", "path": "b c.py", "line": 3, "rule": "F401", "text": EVIL}
        self.store.keep_review(job, "claude-sonnet-5-6", 1464, 2.01, {
            "verdict": "open" if findings else "clear", "usage": vars(usage), "findings": list(findings),
            "dropped": [{"finding": finding(), "reason": EVIL}], "requirements": [EVIL],
            "fixed": [{"finding": finding(title="Mended"), "reason": EVIL}],
            "reports": [{"tool": "ruff", "files": 1, "state": "ran", "messages": [message]}]}, "", at)
        return job


@pytest.fixture
def site(tmp_path: Path) -> Iterator[Site]:
    site = Site(tmp_path)
    yield site
    site.close()


def test_overview_names_unknown_entries_of_the_installation(tmp_path: Path) -> None:
    """@relation(REV-136, scope=function)"""
    text = f"github: {{app_id: 1, private_key_file: /k}}\nrepositories: [a/b]\ndata: {tmp_path}\nlimit: 1\n"
    store = Store(tmp_path / "clawdigger.sqlite3")
    page = web.Page(installation(text), store, "en", NOW).overview(None)
    assert "does not know these entries in clawdigger.yml" in page
    assert "<li>Line 4: <code>limit</code></li>" in page
    assert "these entries" not in web.Page(installation(text.replace("limit: 1\n", "")), store, "en", NOW).overview(None)


def test_overview(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    site.store.sign_of_life("poll", NOW - 20)
    site.review(1, finding())
    site.job(2)
    site.job(3, "skipped", reason="only data")
    site.job(4, "before")
    status, page = site.get()
    assert status == 200
    assert "2.01 $ of 6.00 $" in page
    assert "Blocking findings are open" in page
    assert "1 finding<" in page
    assert "skipped: only data" in page
    assert "a/b#4" not in page
    assert page.index("a/b#2") < page.index("<h2>Reviews</h2>") < page.index("a/b#3") < page.index("a/b#1<")
    _, german = site.get(language="de-DE,de;q=0.9,en;q=0.8")
    assert "2,01 $ von 6,00 $" in german
    assert "Warteschlange" in german


def test_review_and_text_of_strangers(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    job = site.review(1, finding(title=EVIL, text=f"`a < b` {EVIL}", path="b c.py"))
    for path in ("/", f"/jobs/{job.id}", "/consumption"):
        status, page = site.get(path)
        assert (status, page.count("<script"), page.count(OWN_SCRIPT)) == (200, 1, 1)
        assert "default-src 'none'" in site.headers["Content-Security-Policy"]
    _, page = site.get(f"/jobs/{job.id}")
    assert "<code>a &lt; b</code>" in page
    assert f'href="https://github.com/a/b/blob/{job.head}/b%20c.py#L1"' in page
    assert "F401" in page
    assert site.get(f"/jobs/{site.job(2).id}")[1].count("waiting") == 1


def test_principle_of_a_clean_code_remark(site: Site) -> None:
    """@relation(REV-101, scope=function)"""
    job = site.review(1, finding(kind="clean_code", rule="CC-RED-01", severity="none", title="Twice"))
    page = "https://github.com/the78mole/ClawDiggerTunnelVision/blob/main/docs/clean-code"
    assert f'<h3><a href="{page}.md#dry" {NEW_TAB}>DRY</a>: Twice</h3>' in site.get(f"/jobs/{job.id}")[1]
    assert f'<h3><a href="{page}_de.md#dry" {NEW_TAB}>DRY</a>: Twice</h3>' in site.get(f"/jobs/{job.id}", language="de")[1]


def test_consumption(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    site.review(1)
    site.review(2, at=NOW - 3 * 24 * 3600)
    site.review(3, at=NOW - 90 * 24 * 3600)
    _, page = site.get("/consumption")
    assert page.count('class="bar"') == 2
    assert "2,000,000" in page
    assert "4.02 $" in page


def spend(site: Site, repository: str, model: str, millions: int) -> None:
    job = site.store.job(site.store.add_job(repository, 1, f"{model}{millions}", "t", "Title", "", now=NOW, ready_at=NOW) or 0)
    assert job
    site.store.spend(job, model, Usage(input=millions * 1_000_000), NOW - 60)


def test_cost_per_repository_and_model(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    spend(site, "a/small", "claude-sonnet-5-6", 1)
    spend(site, "a/large", "claude-opus-5-6", 2)
    spend(site, "a/large", "claude-sonnet-5-6", 1)
    spend(site, "a/free", "claude-sonnet-5-6", 0)
    _, page = site.get("/consumption")
    assert "<title>a/large: 10.00 $\nclaude-sonnet-5-6: 2.00 $\nclaude-opus-5-6: 8.00 $</title>" in page
    assert page.index("<title>a/large: ") < page.index("<title>a/small: 2.00 $\nclaude-sonnet-5-6: 2.00 $</title>")
    assert "<title>a/free" not in page  # It is only in the table.
    assert page.count('class="part model-0"') == 2
    assert page.count('class="part model-1"') == 1
    assert '<i class="key model-1"></i>claude-opus-5-6' in page
    assert "Kosten je Repository, letzte 30 Tage" in site.get("/consumption", language="de")[1]


def test_cost_per_repository_with_one_and_with_many_models(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    spend(site, "a/b", "claude-sonnet-5-6", 1)
    assert 'class="legend"' not in site.get("/consumption")[1]
    for model in ("claude-sonnet-5-5", "claude-opus-5-5"):
        spend(site, "a/b", model, 2)
    for model in ("claude-opus-5-6", "claude-fable-5-2"):
        spend(site, "a/b", model, 4)
    _, page = site.get("/consumption")
    assert page.count('class="key ') == 4
    assert "\nOther models: 6.00 $</title>" in page


def test_long_names_of_repositories_keep_their_end_in_the_diagram(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    for end in ("backend", "backoffice"):
        spend(site, f"my-organisation/customer-portal-{end}", "claude-sonnet-5-6", 1)
    _, page = site.get("/consumption")
    assert ">my-organisation/c…mer-portal-backend</text>" in page
    assert ">my-organisation/c…-portal-backoffice</text>" in page


def test_empty_database_and_silent_service(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    _, page = site.get()
    assert "has not asked GitHub yet" in page
    assert "No reviews yet." in page
    assert site.get("/consumption")[0] == 200
    site.store.sign_of_life("poll", NOW - 5000)
    assert "The service does not answer" in site.get()[1]


def test_older_reviews(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    for number in range(1, web.PAGE + 3):
        site.job(number, "skipped")
    _, page = site.get()
    assert "a/b#2<" not in page
    assert '<a href="/?before=3">' in page
    _, page = site.get("/?before=3")
    assert "a/b#2<" in page
    assert "a/b#3<" not in page


@pytest.mark.parametrize("path", ["/jobs/99", "/jobs/x", "/x", "//evil.example/", "/../clawdigger.yml"])
def test_unknown_page(site: Site, path: str) -> None:
    """@relation(REV-040, scope=function)"""
    assert site.get(path)[0] == 404


@pytest.mark.parametrize(("host", "status"), [
    ("192.168.1.20:8080", 200), ("[::1]:8080", 200), ("localhost", 200), ("digger.lan:8080", 200), ("DIGGER.lan", 200),
    ("evil.example", 403), ("127.0.0.1.evil.example", 403), ("", 403), ("[", 403),
])
def test_only_known_names(site: Site, host: str, status: int) -> None:
    """@relation(REV-050, scope=function)"""
    assert site.get(host=host)[0] == status


def test_nothing_can_be_changed(site: Site) -> None:
    """@relation(REV-050, scope=function)"""
    assert site.get(method="PUT")[0] == 405
    store = Store.reading(site.path)
    with pytest.raises(sqlite3.OperationalError, match="readonly"):
        store.add_repository("x/y", 1)
    store.close()


def test_database_that_nobody_has_open_or_that_does_not_fit(tmp_path: Path) -> None:
    """@relation(REV-040, scope=function)"""
    path = tmp_path / "clawdigger.sqlite3"
    with pytest.raises(StoreError, match="may not have run yet"):
        Store.reading(path)
    Store(path).close()
    assert os.listdir(tmp_path) == ["clawdigger.sqlite3"]
    store = Store.reading(path)
    assert store.jobs() == []
    store.close()
    assert os.listdir(tmp_path) == ["clawdigger.sqlite3"]
    with sqlite3.connect(path) as database:
        database.execute("PRAGMA user_version = 1")
    with pytest.raises(StoreError, match="schema 1"):
        Store.reading(path)


def test_compose_gives_the_page_no_keys() -> None:
    """@relation(REV-050, REV-117, scope=function)"""
    compose = yaml.safe_load((Path(__file__).parent.parent / "deploy" / "compose.yml").read_text(encoding="utf-8"))
    page = compose["services"]["web"]
    assert page["profiles"] == ["web"]
    assert page["ports"][0].startswith("${CLAWDIGGER_WEB_ADDRESS:-127.0.0.1}:")
    assert [mount for mount in page["volumes"] if not mount.endswith(":ro")] == ["control:/control", "tokens:/tokens"]
    # Not ./secrets, which holds the keys of the service.
    assert [mount for mount in page["volumes"] if "secrets" in mount] == ["./web-secrets:/run/web-secrets:ro"]
    assert "control:/control" in compose["services"]["service"]["volumes"]  # it removes finished orders


@pytest.mark.parametrize(("header", "german"), [
    ("de-DE,de;q=0.9,en;q=0.8", True),
    ("de;q=0,en;q=1", False),
    ("de;q=0.1,en;q=0.9", False),
    ("en;q=0.5, de ; q=0.7", True),
    ("en,de", False),
    ("fr,de;q=0.2", True),
    ("de;q=0", False),
    ("den", False),
    ("", False),
])
def test_language_of_the_browser(header: str, german: bool) -> None:
    """@relation(REV-040, scope=function)"""
    assert web.is_german(header) is german


def test_service_starts_while_the_page_reads(site: Site) -> None:
    """What the page has begun to read does not change under it. @relation(REV-040, scope=function)"""
    site.job(1)
    site.store.close()
    assert not site.path.with_name("clawdigger.sqlite3-wal").exists()
    reading = Store.reading(site.path)
    again = Store(site.path)
    again.sign_of_life("poll", NOW)
    again.close()
    assert len(reading.jobs()) == 1
    reading.close()


def test_copy_is_not_used_if_somebody_writes(site: Site, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-040, scope=function)"""
    site.job(1)
    site.store.close()
    whole = Path.read_bytes

    def slow(path: Path) -> bytes:
        data = whole(path)
        if path == site.path:
            os.utime(path, ns=(1, 1))  # as a checkpoint would
        return data

    monkeypatch.setattr(Path, "read_bytes", slow)
    assert store_module._copy_at_rest(site.path) == b""


# Repositories ----------------------------------------------------------------


def test_repositories_and_what_ran_there(site: Site) -> None:
    """@relation(REV-048, scope=function)"""
    _, page = site.get("/repositories")
    assert "0.00 $" in page
    assert "Nothing has run yet." in site.get("/repositories/a/b")[1]
    site.review(1)
    site.review(2, at=NOW - 90 * DAY)
    asked = site.job(3, requested=True, comment=70)
    for number, author in ((70, "mole"), (71, EVIL)):
        site.store.finish_command(number, "a/b", 3, "", NOW, "review deep", author)
    site.store.finish_command(72, "a/b", 3, "", NOW, "help", "mole")
    site.store.finish_command(73, "a/b", 3, "refused", NOW)
    site.store.spend(asked, "claude-opus-5-6", Usage(output=100_000), NOW)
    site.store.spend(asked, "claude-haiku-5-5", Usage(output=1000), NOW)
    site.store.spend(site.job(4, requested=True), "claude-sonnet-5-6", Usage(output=1000), NOW)
    runs = {(run.command, run.author, run.number, run.model) for run in site.store.runs("a/b")}
    assert runs == {("", "", 1, "claude-sonnet-5-6"), ("", "", 2, "claude-sonnet-5-6"),
                    ("review deep", "mole", 70, "claude-opus-5-6"), ("review deep", "mole", 70, "claude-haiku-5-5"),
                    ("review deep", EVIL, 71, None), ("help", "mole", 72, None), ("review", "", 4, "claude-sonnet-5-6")}
    row = site.store.totals(NOW - DAY)["a/b"]
    assert (row["reviews"], row["pulls"]) == (2, 2)
    assert row["dollars"] == pytest.approx(sum(dollars for _, dollars in site.store.spent()))
    assert row["dollars"] - row["recent"] == pytest.approx(Usage(input=1_000_000, output=1234).cost("claude-sonnet-5-6"))
    _, page = site.get("/repositories/a/b")
    assert page.count("<script") == page.count(OWN_SCRIPT) == 1
    assert "automatic review</td><td>ClawDigger</td><td class=\"right\">2</td><td><span class=\"line\">claude-sonnet-5-6: 2 ×" in page
    assert "not recorded" in page
    assert "a/b#1<" in page
    assert '<a href="/repositories/a/b" aria-label="Details: a/b">' in site.get("/repositories")[1]


def test_pause_and_end(site: Site) -> None:
    """@relation(REV-049, scope=function)"""
    assert "Paused:" not in site.get()[1]
    assert site.send("action=pause") == 303
    assert site.headers["Location"] == "/repositories/a/b"
    assert os.listdir(site.control) == ["pause-a%2Fb"]
    assert 'Paused: <a href="/repositories/a/b">' in site.get()[1]
    assert "paused since" in site.get("/repositories")[1]
    assert 'value="end">End the pause' in site.get("/repositories/a/b")[1]
    assert site.send("action=pause") == site.send("action=end") == site.send("action=end") == 303
    assert os.listdir(site.control) == []


@pytest.mark.parametrize(("change", "status"), [
    ({"Origin": "http://evil.example"}, 403), ({"Origin": "null"}, 403), ({"Origin": ""}, 403),
    ({"Host": "evil.example", "Origin": "http://evil.example"}, 403), ({"path": "/repositories/c/d"}, 404),
    ({"body": "action=x"}, 400), ({"Content-Length": "x"}, 400),
])
def test_forms_that_are_refused(site: Site, change: dict[str, str], status: int) -> None:
    """@relation(REV-050, scope=function)"""
    assert site.send(**{"body": "action=pause"} | change) == status
    assert os.listdir(site.control) == []


def test_page_without_the_folder_for_pauses(site: Site) -> None:
    """@relation(REV-049, scope=function)"""
    site.control.rmdir()
    _, page = site.get("/repositories/a/b")
    assert "<button" not in page
    assert "Pausing is not possible" in page
    assert site.send("action=pause") == 500


def test_folder_of_the_image_without_the_volume(site: Site, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-049, scope=function)"""
    monkeypatch.setattr(os, "access", lambda *_: False)  # as on a disk that is read-only
    assert "Pausing is not possible" in site.get("/repositories/a/b")[1]


# Whole repositories ------------------------------------------------------------


def test_whole_repository_is_ordered_and_confirmed(site: Site) -> None:
    """@relation(REV-052, REV-120, scope=function)"""
    address = "/repositories/a/b"
    _, page = site.get(address)
    assert 'value="standard">Standard<' in page
    assert 'value="deep">Deep<' in page
    assert site.send("action=deep") == 303
    assert (site.control / "order-a%2Fb").read_text() == "deep"
    _, page = site.get(address)
    assert 'content="5"' in page
    assert "The estimate appears here in a moment" in page
    assert 'value="deep"' not in page
    (site.control / "order-a%2Fb").unlink()
    number = site.store.offer("a/b", "c" * 40, "Whole repository", True, [(5, ("a.py",)), (7, ("b.py",))], ["big"], 12.5, NOW)
    _, page = site.get(address)
    assert "About 12.50 $" in page
    assert "12 lines in 2 parts, commit cccccccccccc, Deep" in page
    assert "0.00 $ of 6.00 $" in page
    assert f'value="start-{number}">Start<' in page
    assert "whole repository" not in site.get("/")[1]
    assert site.send(f"action=start-{number}") == 303
    assert (site.control / "order-a%2Fb").read_text() == f"start {number}"
    (site.control / "order-a%2Fb").unlink()
    job = site.store.job(number)
    assert job
    site.store.postpone(job, NOW + 60, "the limit")
    site.store.keep_part(job, 1, {}, NOW)
    _, page = site.get(address)
    assert "1 of 2 parts are finished, 0.00 $ of about 12.50 $" in page
    assert f'value="stop-{number}">Stop<' in page
    assert "a/b, whole repository" in site.get("/")[1]


def test_review_that_ended_early_can_be_continued(site: Site) -> None:
    """@relation(REV-103, scope=function)"""
    parts = [(5, ("a.py",)), (7, ("b.py",)), (9, ("c.py",))]
    number = site.store.offer("a/b", "c" * 40, "Whole repository", False, parts, [], 12.5, NOW)
    job = site.store.job(number)
    assert job
    site.store.keep_part(job, 1, {}, NOW)
    assert 'value="continue"' not in site.get("/repositories/a/b")[1]
    site.store.keep_review(job, "m", 5, 1.0, {}, "", NOW)
    _, page = site.get("/repositories/a/b")
    assert "ended after 1 of 3 parts" in page
    assert "the other 2, in the same commit cccccccccccc" in page
    assert site.send("action=continue") == 303
    assert (site.control / "order-a%2Fb").read_text() == "continue"
    assert "The estimate appears here in a moment" in site.get("/repositories/a/b")[1]
    (site.control / "order-a%2Fb").unlink()
    site.store.offer("a/b", job.head, "Whole repository", False, site.store.left_parts(job), [], 8.0, NOW, number)
    _, page = site.get("/repositories/a/b")
    assert "16 lines in 2 parts" in page
    assert "1 parts are finished already" in page
    later = site.store.job(number + 1)
    assert later
    site.store.keep_advisory(job, "https://github.com/a/b/security/advisories/GHSA-1", "")
    site.store.keep_issue(later, 12)
    site.store.add_post(later.id, NOW)
    data = {"verdict": "open", "usage": vars(Usage()), "findings": [], "dropped": [], "requirements": [], "fixed": [],
            "reports": [], "parts": {"done": 3, "total": 3}, "ended": "", "left_out": []}
    site.store.keep_review(later, "m", 16, 1.0, data, "", NOW)
    _, page = site.get(f"/jobs/{later.id}")
    assert "GHSA-1" in page  # the draft of the earlier review has findings of this result


def test_whole_repository_in_batches_and_at_a_time(site: Site) -> None:
    """@relation(REV-073, REV-074, scope=function)"""
    order = site.control / "order-a%2Fb"
    number = site.store.offer("a/b", "c" * 40, "Whole repository", False, [(5, ("a.py",))], [], 12.5, NOW)
    _, page = site.get("/repositories/a/b")
    assert "or 6.25 $ with the Batch API" in page
    assert 'type="time" name="at" value="04:00"' in page
    assert 'http-equiv="refresh"' not in page  # it would undo what somebody is choosing
    assert '<button formmethod="dialog" hidden></button><label' in page  # the Enter key presses the first button
    assert site.send(f"batch=on&at=04%3A00&action=start-{number}") == 303
    assert order.read_text() == f"start {number} batch"
    assert site.send(f"batch=on&by=&at=04%3A00&action=start-{number}") == 303
    assert order.read_text() == f"start {number} batch"
    assert site.send(f"by=06%3A00&at=04%3A00&action=start-{number}") == 303
    assert order.read_text() == f"start {number}"  # the page hides this time without the check mark
    assert site.send(f"batch=on&by=03%3A00&at=04%3A00&action=later-{number}") == 303
    start, by = order.read_text().removeprefix(f"start {number} ").split(" batch by=")
    assert int(by) - int(start) == 23 * 3600  # counted from the start
    assert site.send(f"batch=on&by=3&action=start-{number}") == 400
    assert site.send(f"at=04%3A00&action=later-{number}") == 303
    at = int(order.read_text().removeprefix(f"start {number} "))
    assert 0 < at - NOW <= 25 * 3600
    assert f"{datetime.fromtimestamp(at):%H:%M:%S}" == "04:00:00"
    assert site.send(f"batch=on&at=4&action=later-{number}") == 400
    assert site.send(f"batch=on&action=later-{number}") == 400
    order.unlink()
    job = site.store.job(number)
    assert job
    site.store.start_whole(job, at, True, at + 3600)
    _, page = site.get("/repositories/a/b")
    assert "<p>Starts at " in page
    assert ", with the Batch API, finished by about " in page
    assert "of about 6.25 $" in page
    assert f'value="stop-{number}">Stop<' in page
    assert f'value="abort-{number}"' not in page  # nothing has begun
    site.store.begin(job, "claude-sonnet-5-6", 6.25, NOW)
    site.store.begin_part(job, 1)
    _, page = site.get("/repositories/a/b")
    assert f'value="stop-{number}">Stop</button><button name="action" value="abort-{number}">Stop at once<' in page
    assert 'role="tooltip"' in page
    assert site.send(f"action=abort-{number}") == 303
    assert order.read_text() == f"abort {number}"
    order.unlink()
    site.store.stop_parts(job, NOW, "stopped")
    _, page = site.get("/repositories/a/b")
    assert f'value="stop-{number}"' not in page
    assert f'value="abort-{number}"' in page


@pytest.mark.parametrize(("clock_time", "hours"), [("13:00", 1), ("12:00", 24), ("11:30", 23.5)])
def test_next_time_of_the_day(clock_time: str, hours: float) -> None:
    """@relation(REV-074, scope=function)"""
    noon = datetime(2026, 6, 15, 12).timestamp()
    assert web._next(clock_time, noon) - noon == hours * 3600


def test_result_of_a_whole_repository(site: Site) -> None:
    """@relation(REV-052, REV-120, scope=function)"""
    number = site.store.offer("a/b", "c" * 40, "Whole repository", False, [(5, ("a.py",))], [], 1, NOW)
    job = site.store.job(number)
    assert job
    site.store.keep_review(job, "claude-sonnet-5-6", 5, 1, {
        "verdict": "open", "usage": vars(Usage()), "findings": [finding(path="a.py")], "dropped": [], "requirements": [],
        "fixed": [], "reports": [], "parts": {"done": 1, "total": 3}, "ended": "stopped", "left_out": [EVIL]}, "", NOW)
    _, page = site.get(f"/jobs/{number}")
    assert "1 of 3 (stopped)" in page
    assert "Not reviewed, too large" in page
    assert page.count("<script") == page.count(OWN_SCRIPT) == 1
    assert "/pull/0" not in page
    assert f"/blob/{'c' * 40}/a.py#L1" in page
    assert f'Last time: <a href="/jobs/{number}">' in site.get("/repositories/a/b")[1]
    assert "On GitHub" not in page
    site.store.add_post(number, NOW)
    assert "On GitHub: is being written" in site.get(f"/jobs/{number}")[1]
    site.store.keep_issue(job, 12)
    site.store.keep_advisory(job, "", EVIL)
    site.store.finish_post(number, "done")
    _, page = site.get(f"/jobs/{number}")
    assert '<a href="https://github.com/a/b/issues/12" ' + NEW_TAB + '>Issue 12</a>' in page
    assert "Confidential findings only stand here: " in page
    assert page.count("<script") == page.count(OWN_SCRIPT) == 1
    site.store.keep_advisory(job, "https://github.com/a/b/security/advisories/GHSA-1", "")
    assert '/advisories/GHSA-1" ' + NEW_TAB + '>Draft of a security advisory</a>' in site.get(f"/jobs/{number}")[1]


@pytest.mark.parametrize("body", ["action=start-", "action=start-x", "action=start 1", "action=pause&x=1", "action=deep\n",
                                  "action=pause&at=04%3A00", "action=start-1&action=stop-1", "action=later-1&at=24%3A00"])
def test_orders_that_are_refused(site: Site, body: str) -> None:
    """@relation(REV-052, scope=function)"""
    assert site.send(body) == 400
    assert os.listdir(site.control) == []


# Waiting reviews ----------------------------------------------------------------


def test_waiting_review_is_started(site: Site) -> None:
    """@relation(REV-072, scope=function)"""
    button = '<form class="switch" method="post" action="/jobs/{}"><button name="action" value="start">Start now<'
    job = site.job(1)
    for path in ("/", f"/jobs/{job.id}"):
        assert button.format(job.id) in site.get(path)[1]
    assert "Jetzt starten" in site.get(language="de")[1]
    assert site.send("action=start", f"/jobs/{job.id}") == 303
    assert site.headers["Location"] == "/"
    assert os.listdir(site.control) == [f"start-{job.id}"]
    _, page = site.get()
    assert "The service has not taken the order yet." in page
    assert 'content="5"' in page
    assert "Start now" not in page
    site.store.finish_command(-job.id, "a/b", 1, "", NOW, "review", "web page")
    assert "Webseite" in site.get("/repositories/a/b", "de")[1]


def test_mark_for_limits_is_not_shown(site: Site) -> None:
    """@relation(REV-072, scope=function)"""
    job = site.job(1)
    site.store.postpone(job, NOW + 60, "limit: 0.50 $ are left")
    for path in ("/", f"/jobs/{job.id}"):
        _, page = site.get(path)
        assert "0.50 $ are left" in page and "limit: " not in page and "Start now" not in page


def test_reviews_without_the_button(site: Site) -> None:
    """@relation(REV-072, scope=function)"""
    site.job(1, requested=True)
    site.job(2, ready_at=NOW - 1)  # only others are first
    done = site.job(3, "skipped")
    assert "Start now" not in site.get()[1] + site.get(f"/jobs/{done.id}")[1]
    site.job(4)
    assert "Start now" in site.get()[1]
    site.send("action=pause")
    assert "Start now" not in site.get()[1]
    site.send("action=end")
    site.control.rmdir()
    assert "Start now" not in site.get()[1]
    assert site.send("action=start", "/jobs/4") == 500


@pytest.mark.parametrize(("change", "status"), [
    ({"Origin": "http://evil.example"}, 403), ({"body": "action=pause"}, 400), ({"path": "/jobs/x"}, 404),
    ({"path": "/jobs/1/x"}, 404), ({"path": "/jobs/../1"}, 404)])
def test_starts_that_are_refused(site: Site, change: dict[str, str], status: int) -> None:
    """@relation(REV-050, REV-072, scope=function)"""
    assert site.send(**{"body": "action=start", "path": "/jobs/1"} | change) == status
    assert os.listdir(site.control) == []


# Links to the project --------------------------------------------------------


def test_links_to_the_project(site: Site) -> None:
    """@relation(REV-059, scope=function)"""
    for path in ("/", "/repositories", "/repositories/a/b", "/consumption", "/x"):
        _, page = site.get(path)
        assert f'<a href="{project.REPOSITORY}"' in page
        assert f'<a href="{project.PAGES}" {NEW_TAB}>Pages</a>' in page
        assert "stargazers" not in page  # not known
    assert '<a href="https://github.com/the78mole/ClawDiggerTunnelVision/stargazers" ' + NEW_TAB + ' aria-label="1234 stars">★ 1,234</a>' in (
        web.Frame("en", stars=1234).html("x", ""))


def test_stars_are_asked_for_rarely() -> None:
    """@relation(REV-059, REV-126, scope=function)"""
    asked: list[str] = []
    answers: list[Any] = [{"stargazers_count": 5}, PlatformError("down"), {}, []]
    done = threading.Semaphore(0)

    def ask(_method: str, address: str, _headers: dict[str, str], _body: bytes | None) -> Any:
        asked.append(address)
        done.release()
        answer = answers[len(asked) - 1]
        if isinstance(answer, Exception):
            raise answer
        return answer

    now = [NOW]
    stars = project.Stars(ask, lambda: now[0])
    stars.refresh()
    assert done.acquire(timeout=5)
    assert asked == ["https://api.github.com/repos/the78mole/ClawDiggerTunnelVision"]
    for _ in range(3):
        now[0] += project.AGE
        assert (stars(), stars()) == (5, 5)
        assert done.acquire(timeout=5)
    assert len(asked) == 4


# Version -----------------------------------------------------------------------


@pytest.mark.parametrize(("own", "newest", "shown", "hidden"), [
    ("0.9.1", "0.10.0", "Update to 0.10.0 available", "up to date"),
    ("0.10.0", "0.10.0", "up to date", "Update to"),
    ("0.10.1", "0.10.0", "up to date", "Update to"),
    ("0.10.0", None, "Version 0.10.0", "up to date"),
    ("0.0.0", "0.10.0", "Version 0.0.0", "Update to"),
])
def test_version_and_update(tmp_path: Path, monkeypatch: pytest.MonkeyPatch, own: str, newest: str | None, shown: str,
                            hidden: str) -> None:
    """@relation(REV-091, scope=function)"""
    monkeypatch.setattr(web, "version", lambda _name: own)
    site = Site(tmp_path, lambda: newest)
    try:
        for path in ("/", "/repositories", "/consumption", "/x"):
            _, page = site.get(path)
            assert f"Version {own}" in page
            assert shown in page
            assert hidden not in page
            assert (f'href="{project.REPOSITORY}/releases/tag/v{newest}"' in page) == shown.startswith("Update")
    finally:
        site.close()


def test_page_for_signing_in_hides_the_version() -> None:
    """@relation(REV-091, scope=function)"""
    assert "Version" not in web.Frame("en").html("x", "")


def test_newest_release() -> None:
    """@relation(REV-091, scope=function)"""
    asked: list[str] = []
    answers: list[Any] = [{"tag_name": "v1.20.3"}, PlatformError("down"), {"tag_name": f"v1.0.0{EVIL}"}, {}, {"tag_name": "1.21.0"}]

    def ask(_method: str, address: str, _headers: dict[str, str], _body: bytes | None) -> Any:
        asked.append(address)
        answer = answers[len(asked) - 1]
        if isinstance(answer, Exception):
            raise answer
        return answer

    newest = project.Newest(ask, lambda: -1.0)  # never asks by itself
    seen = []
    for _ in answers:
        newest.refresh()
        seen.append(newest())
    assert seen == ["1.20.3"] * 4 + ["1.21.0"]
    assert set(asked) == {"https://api.github.com/repos/the78mole/ClawDiggerTunnelVision/releases/latest"}


# Changes while the page is open --------------------------------------------------


def test_events_tell_about_changes(site: Site, monkeypatch: pytest.MonkeyPatch) -> None:
    """@relation(REV-092, scope=function)"""
    monkeypatch.setattr(web_site, "LOOK", 0.02)
    connection = http.client.HTTPConnection("127.0.0.1", site.server.port, timeout=10)
    connection.request("GET", "/events", headers={"Host": "127.0.0.1"})
    answer = connection.getresponse()
    assert (answer.status, answer.headers["Content-Type"]) == (200, "text/event-stream")
    came = threading.Semaphore(0)

    def read() -> None:
        with contextlib.suppress(OSError, ValueError, AttributeError):  # the end of the test closes the connection
            while line := answer.readline():
                if line == b"data: changed\n":
                    came.release()

    threading.Thread(target=read, daemon=True).start()
    assert came.acquire(timeout=5)  # at once, because something may have changed before
    assert not came.acquire(timeout=0.3)
    for change in (lambda: site.job(), lambda: (site.control / "pause-a%2Fb").touch(),
                   lambda: (site.control / "pause-a%2Fb").unlink()):
        time.sleep(0.05)
        change()
        assert came.acquire(timeout=5)
        while came.acquire(timeout=0.2):  # one change can be several writes
            pass
    monkeypatch.setattr(web_site, "AT_LEAST", 0.1)  # some things only change with the time
    assert came.acquire(timeout=5)
    connection.close()


def test_only_the_own_script_may_run(site: Site) -> None:
    """@relation(REV-092, scope=function)"""
    status, script = site.get("/web.js")
    assert status == 200
    assert "EventSource" in script
    assert site.headers["Content-Type"].startswith("text/javascript")
    _, page = site.get()
    assert page.count("<script") == page.count(OWN_SCRIPT) == 1
    policy = site.headers["Content-Security-Policy"].split("; ")
    assert "script-src 'self'" in policy
    assert "connect-src 'self'" in policy
    assert '<noscript><meta http-equiv="refresh" content="60"></noscript>' in page
    assert "<script" not in web.Frame("en").html("x", "", signed_in=False)


def test_tab_of_the_page_is_marked(site: Site) -> None:
    """@relation(REV-040, scope=function)"""
    job = site.review(1, finding())
    for path, tab in (("/", "/"), (f"/jobs/{job.id}", "/"), (f"/jobs/{site.job(2).id}", "/"), ("/repositories", "/repositories"),
                      ("/repositories/a/b", "/repositories"), ("/consumption", "/consumption")):
        _, page = site.get(path)
        assert page.count("aria-current") == page.count(f'<a href="{tab}" aria-current="true">') == 1
    assert "aria-current" not in site.get("/x")[1]


@pytest.mark.parametrize(("name", "seconds", "shown", "german"), [
    ("5 hours", 85 * 60, "(in 1h 25m)", "(in 1h 25m)"),
    ("5 hours", 5, "(in 1m)", "(in 1m)"),
    ("5 hours", 3600, "(in 1h 0m)", "(in 1h 0m)"),
    ("week", 6 * DAY + 3 * 3600 - 30, "(in 6d 3h 0m)", "(in 6d 3h 0m)"),
    ("month", 12 * DAY, "(in 12 days)", "(in 12 Tagen)"),
    ("month", DAY, "(in 1 day)", "(in 1 Tag)"),
    ("month", 20 * 60, "(in 20m)", "(in 20m)"),
])
def test_time_until_a_limit_starts_anew(site: Site, monkeypatch: pytest.MonkeyPatch, name: str, seconds: int, shown: str,
                                        german: str) -> None:
    """@relation(REV-093, scope=function)"""
    monkeypatch.setattr(web.limits, "windows", lambda *_: [Window(name, 6.0, 1.0, NOW + seconds)])
    assert shown in site.get()[1]
    assert german in site.get(language="de")[1]


def test_page_can_say_that_it_is_out_of_date(site: Site) -> None:
    """@relation(REV-092, scope=function)"""
    assert '<p id="stale" class="bad" role="status" data-text="⚠ The web page does not answer' in site.get()[1]
    assert "stale" not in web.Frame("en").html("x", "", signed_in=False)
