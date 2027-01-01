"""Serves the web page with FastAPI: who may ask, and which page or change belongs to which address.

What the pages contain stands in ``web.py``. Forms come back to the address of their page, and everything but a few files
and the sign-in needs a session if the settings have ``web.sign_in``.
"""

from __future__ import annotations

import asyncio
import contextlib
import logging
import re
import time
from collections.abc import AsyncIterator, Callable, Collection
from dataclasses import dataclass
from http import HTTPStatus
from importlib.resources import files
from pathlib import Path
from typing import Annotated
from urllib.parse import parse_qs

from fastapi import APIRouter, Depends, FastAPI, Request
from fastapi.responses import (
    HTMLResponse,
    PlainTextResponse,
    RedirectResponse,
    Response,
    StreamingResponse,
)
from starlette.concurrency import run_in_threadpool
from starlette.datastructures import Headers, MutableHeaders
from starlette.types import ASGIApp, Message, Receive, Scope, Send

from clawdigger import serving, signin, web
from clawdigger.access import (
    LEVELS,
    MAX_BUDGET,
    MAX_DAYS,
    MAX_NAME,
    NONE,
    Creator,
    Rights,
    Tokens,
)
from clawdigger.control import PUBLISH, QUIET, Control, Repositories
from clawdigger.github import Send as Ask
from clawdigger.github import send
from clawdigger.logs import in_one_line
from clawdigger.settings import Settings
from clawdigger.signin import SignIn, SignInError
from clawdigger.store import UNUSABLE, Store, StoreError
from clawdigger.web import TOKENS, Frame, Page, known_host

log = logging.getLogger("clawdigger")

#: Seconds between two looks for changes while a browser shows a page.
LOOK = 1.0
#: After so many seconds, the browser is told to look in any case: some things only change with the time, such as
#: limits. Reverse proxies also end connections that stay silent for a minute.
AT_LEAST = 30.0
MAX_BODY = 50_000  # bytes, a form can name many repositories
PATIENCE = 20  # seconds for the body of a form

_HEADERS = {
    "Content-Security-Policy": "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; "
                               "img-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
    "X-Content-Type-Options": "nosniff",
    # With "no-referrer", browsers would hide from ``Door`` that a form is from this page.
    "Referrer-Policy": "same-origin",
    "Cache-Control": "no-store",
}


class Door:
    """Refuses requests under other names and forms of other web pages, and gives every answer the same headers."""

    def __init__(self, app: ASGIApp, names: tuple[str, ...]) -> None:
        self._app, self._names = app, names

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] == "lifespan":
            return await self._app(scope, receive, send)
        if scope["type"] != "http":
            return None  # there are no WebSockets here

        async def with_headers(message: Message) -> None:
            if message["type"] == "http.response.start":
                headers = MutableHeaders(scope=message)
                for name, value in _HEADERS.items():
                    headers.setdefault(name, value)
            await send(message)

        return await (self._refusal(scope) or self._app)(scope, receive, with_headers)

    def _refusal(self, scope: Scope) -> Response | None:
        """@relation(REV-050, scope=function)"""
        headers = Headers(scope=scope)
        host = headers.get("host", "")
        try:
            known = known_host(host, self._names)
        except ValueError:
            known = False
        if not known:
            return _plain(HTTPStatus.FORBIDDEN, "Unknown name. Add it to web.names in clawdigger.yml, or use the IP address.")
        # Browsers name the page that a form is from. Without this, any web page could send one.
        if scope["method"] == "POST" and headers.get("origin", "").partition("://")[2].lower() != host.lower():
            return _plain(HTTPStatus.FORBIDDEN, "This form is not from this page.")
        return None


class _SignInNeededError(Exception):
    """This request has no session."""


async def _body(request: Request) -> bytes:
    """Nothing if it is too large or does not come, which then fits to no form."""
    length = request.headers.get("content-length", "")
    if not re.fullmatch(r"[0-9]{1,6}", length) or int(length) > MAX_BODY:
        return b""
    try:
        async with asyncio.timeout(PATIENCE):
            return await request.body()
    except TimeoutError:
        return b""


Body = Annotated[bytes, Depends(_body)]


def app(settings: Settings, clock: Callable[[], float] = time.time, ask: Ask = send,
        stars: Callable[[], int | None] = lambda: None, newest: Callable[[], str | None] = lambda: None) -> ASGIApp:
    """The web page. ``ask`` sends the questions to GitHub when somebody signs in.

    @relation(REV-040, REV-050, scope=function)
    """
    ways = SignIn(settings, clock, ask)
    if not ways.needed:
        log.warning("the web page has no sign-in: everybody who reaches it can use it, see web.sign_in")
    found = FastAPI(title="ClawDigger", openapi_url=None, docs_url=None, redoc_url=None, redirect_slashes=False)

    @found.exception_handler(_SignInNeededError)
    def _sign_in_first(_request: Request, _error: _SignInNeededError) -> Response:
        return _go("/sign-in")

    def signed_in(request: Request) -> None:
        if ways.needed and not _person(ways, request):
            raise _SignInNeededError

    _files(found)
    _sign_in(found, ways, stars)
    # Also decides about unknown addresses, so that nobody learns without a session which ones exist.
    inside = APIRouter(dependencies=[Depends(signed_in)], redirect_slashes=False)
    _Inside(settings, ways, clock, stars, newest).add_to(inside)
    found.include_router(inside)
    return Door(found, settings.web_names)


def serve(settings: Settings, address: str, port: int, stars: Callable[[], int | None],
          newest: Callable[[], str | None]) -> None:
    """@relation(REV-117, scope=function)"""
    # Every open page holds a connection, and must not delay a restart for long.
    serving.serve(app(settings, stars=stars, newest=newest), address, port, most=200, patience=2)


def _files(found: FastAPI) -> None:
    def add(name: str, kind: str, headers: dict[str, str]) -> None:
        content = files("clawdigger").joinpath(name).read_bytes()
        found.add_api_route(f"/{name}", lambda: Response(content, media_type=kind, headers=headers), methods=["GET"])

    add("web.css", "text/css", {})
    add("web.js", "text/javascript", {})
    add("copy.js", "text/javascript", {})
    add("logo.png", "image/png", {"Cache-Control": "max-age=86400"})


def _sign_in(found: FastAPI, ways: SignIn, stars: Callable[[], int | None]) -> None:
    """@relation(REV-057, scope=function)"""

    def form(request: Request, error: SignInError | None = None) -> Response:
        return _html(Frame(_language(request), stars=stars()).sign_in(ways, error),
                     HTTPStatus.FORBIDDEN if error else HTTPStatus.OK)

    @found.get("/sign-in")
    def page(request: Request) -> Response:
        return _go("/") if not ways.needed or _person(ways, request) else form(request)

    if ways.has_password:
        @found.post("/sign-in")
        def by_password(request: Request, body: Body) -> Response:
            fields = _fields(body)
            name, password = (fields.get(key, [""])[0] for key in ("name", "password"))
            try:
                token = ways.by_password(name, password)
            except SignInError as error:
                return form(request, error)
            # The browser says itself how it reaches the page, also behind a reverse proxy.
            encrypted = request.headers["origin"].lower().startswith("https://")
            return _go("/", signin.cookie(signin.SESSION, token, signin.LIFETIME, encrypted))

    if github := ways.github:
        encrypted = ways.address.startswith("https://")

        @found.get(signin.START)
        def to_github() -> Response:
            address, started = github.start()
            return _go(address, signin.cookie(signin.STARTED, started, signin.STARTED_LIFETIME, encrypted))

        @found.get(signin.CALLBACK)
        def back(request: Request, state: str = "", code: str = "") -> Response:
            try:
                token = ways.begin(*github.finish(_cookie(request, signin.STARTED), state, code))
            except SignInError as error:
                return form(request, error)
            return _go("/", signin.cookie(signin.SESSION, token, signin.LIFETIME, encrypted))


class _Inside:
    """All addresses for people who may use the page."""

    def __init__(self, settings: Settings, ways: SignIn, clock: Callable[[], float], stars: Callable[[], int | None],
                 newest: Callable[[], str | None]) -> None:
        self._settings, self._ways, self._clock, self._stars, self._newest = settings, ways, clock, stars, newest
        self._database = settings.data / "clawdigger.sqlite3"
        self._control, self._tokens = Control(settings.control), Tokens(settings.tokens)
        self._repositories = Repositories(settings, self._control)

    def add_to(self, router: APIRouter) -> None:
        for path, page in (
            ("/", self.overview), ("/repositories", self.repositories), ("/repositories/{owner}/{name}", self.repository),
            ("/consumption", self.consumption), ("/jobs/{job}", self.job), (TOKENS, self.tokens),
            (f"{TOKENS}/{{token}}", self.token), ("/events", self.events), ("/{path:path}", self.missing),
        ):
            router.add_api_route(path, page, methods=["GET"])
        for path, change in (
            ("/sign-out", self.sign_out), ("/repositories", self.search), ("/repositories/{owner}/{name}", self.order),
            ("/jobs/{job}", self.start), (TOKENS, self.create_token), (f"{TOKENS}/{{token}}", self.change_token),
            ("/{path:path}", self.nothing),
        ):
            router.add_api_route(path, change, methods=["POST"])

    # Pages -----------------------------------------------------------------

    def _show(self, request: Request, content: Callable[[Page], str | None], status: HTTPStatus = HTTPStatus.OK) -> Response:
        try:
            store = Store.reading(self._database)
            try:
                page = Page(self._settings, store, _language(request), self._clock(), self._creator(request), self._stars(),
                            self._newest())
                body = content(page)
                return _html(body, status) if body else _html(page.missing(), HTTPStatus.NOT_FOUND)
            finally:
                store.close()
        except StoreError as error:
            log.error("the web page cannot read the database: %s", error)
            return _plain(HTTPStatus.SERVICE_UNAVAILABLE, UNUSABLE)
        except Exception:
            log.exception("the page %r failed", in_one_line(request.url.path))
            return _plain(HTTPStatus.INTERNAL_SERVER_ERROR, "This page failed. See the log.")

    def overview(self, request: Request, before: str = "") -> Response:
        return self._show(request, lambda page: page.overview(_number(before)))

    def repositories(self, request: Request) -> Response:
        return self._show(request, Page.repositories)

    def repository(self, request: Request, owner: str, name: str, before: str = "") -> Response:
        """Which repositories there are can change at any time."""
        known = self._known(owner, name)
        return self._show(request, lambda page: page.repository(known, _number(before)) if known else None)

    def consumption(self, request: Request) -> Response:
        return self._show(request, Page.consumption)

    def job(self, request: Request, job: str) -> Response:
        number = _number(job)
        return self._show(request, lambda page: None if number is None else page.job(number))

    def tokens(self, request: Request) -> Response:
        return self._show(request, Page.tokens)

    def token(self, request: Request, token: str) -> Response:
        return self._show(request, lambda page: page.token(token))

    def missing(self, request: Request) -> Response:
        return self._show(request, lambda _page: None)

    async def events(self, request: Request) -> Response:
        """Says when something may have changed, and nothing about what. The browser then fetches the page.

        Every open page waits here, so this must not take a thread for itself.

        @relation(REV-092, scope=function)
        """
        async def changes() -> AsyncIterator[bytes]:
            told, at = None, 0.0
            while not self._ways.needed or _person(self._ways, request):
                state = await run_in_threadpool(_state_of, self._database, self._settings.control, self._settings.tokens)
                if state != told or time.monotonic() - at >= AT_LEAST:
                    told, at = state, time.monotonic()
                    yield b"data: changed\n\n"
                await asyncio.sleep(LOOK)

        # nginx would otherwise keep the messages back.
        return StreamingResponse(changes(), headers={"Content-Type": "text/event-stream", "X-Accel-Buffering": "no"})

    # Changes ---------------------------------------------------------------

    def _creator(self, request: Request) -> Creator | None:
        return self._ways.creator(_cookie(request, signin.SESSION))

    def _by(self, request: Request) -> str:
        """For the log."""
        person = _person(self._ways, request)
        return f" by {in_one_line(person)}" if person else ""

    def _known(self, owner: str, name: str) -> str | None:
        repository = f"{owner}/{name}"
        return repository if repository in (*self._repositories.active(), *self._repositories.inactive()) else None

    def sign_out(self, request: Request) -> Response:
        self._ways.end(_cookie(request, signin.SESSION))
        return _go("/")

    def nothing(self) -> Response:
        return _plain(HTTPStatus.NOT_FOUND, "This page does not exist.")

    def search(self, request: Request, body: Body) -> Response:
        """@relation(REV-085, scope=function)"""
        if body != b"action=search":
            return _unknown()
        with _Saving("the list of repositories") as saving:
            self._control.search()
            log.info("a new list of repositories is asked for%s", self._by(request))
        return saving.failure or _go("/repositories")

    def order(self, request: Request, owner: str, name: str, body: Body) -> Response:
        """Activates or pauses a repository or ends that, or orders something for the review of all of it.

        @relation(REV-049, REV-052, REV-086, scope=function)
        """
        repository = self._known(owner, name)
        if repository is None:
            return self.nothing()
        control, order = self._control, web.order_of(body, self._clock())
        fits = (order in ("activate", "quiet")) != (repository in self._repositories.active())
        if not order or not fits or (order == "deactivate" and self._repositories.is_fixed(repository)):
            return _unknown()
        with _Saving(repository) as saving:
            if order == "pause":
                control.pause(repository)
            elif order == "end":
                control.end_pause(repository)
            elif order == "deactivate":
                control.deactivate(repository)
            elif order in ("activate", "quiet"):
                control.activate(repository, PUBLISH if order == "activate" else QUIET)
            else:
                control.give_order(repository, order)
            log.info("%s: %s%s", repository, in_one_line(order), self._by(request))
        return saving.failure or _go(web.address_of(repository))

    def start(self, request: Request, job: str, body: Body) -> Response:
        """Starts a review that waits. @relation(REV-072, scope=function)"""
        number = _number(job)
        if number is None:
            return self.nothing()
        if body != b"action=start":
            return _unknown()
        with _Saving(f"job {number}") as saving:
            self._control.start(number, _person(self._ways, request))
            log.info("job %d: start%s", number, self._by(request))
        return saving.failure or _go("/")  # the queue, because a new job may replace this one

    def create_token(self, request: Request, body: Body) -> Response:
        """@relation(REV-095, scope=function)"""
        creator, fields = self._creator(request), _fields(body)
        if not self._tokens.possible:
            return self.nothing()
        if creator is None or fields.get("action") != ["create"]:
            return _unknown()
        wish, days = _wish(fields, self._repositories.active()), fields.get("days", [""])[0]
        if wish is None or not re.fullmatch(r"[0-9]{1,3}", days) or not 1 <= int(days) <= MAX_DAYS:
            return self._show(request, lambda page: page.tokens(error=True), HTTPStatus.BAD_REQUEST)
        now, token, secret = self._clock(), None, ""
        with _Saving("access tokens") as saving:
            token, secret = self._tokens.create(wish.name, wish.rights, creator, now, now + int(days) * 24 * 3600)
            log.info("access token %s (%s) created by %s", token.id, token.name, in_one_line(creator.name))
        return saving.failure or self._show(request, lambda page: page.created_token(token, secret))

    def change_token(self, request: Request, token: str, body: Body) -> Response:
        """@relation(REV-098, scope=function)"""
        creator, fields = self._creator(request), _fields(body)
        found = self._tokens.get(token, creator) if creator else None
        if found is None or creator is None:
            return self.nothing()
        if fields.get("action") == ["revoke"]:
            with _Saving("access tokens") as saving:
                self._tokens.revoke(found)
                log.info("access token %s (%s) revoked by %s", found.id, found.name, in_one_line(creator.name))
            return saving.failure or _go(TOKENS)
        if fields.get("action") != ["change"]:
            return _unknown()
        wish = _wish(fields, web.repositories_for(found, self._repositories))
        if wish is None:
            return self._show(request, lambda page: page.token(token, error=True), HTTPStatus.BAD_REQUEST)
        with _Saving("access tokens") as saving:
            self._tokens.change(found, wish.name, wish.rights)
            log.info("access token %s (%s) changed by %s", found.id, wish.name, in_one_line(creator.name))
        return saving.failure or _go(TOKENS)


class _Saving(contextlib.AbstractContextManager["_Saving"]):
    """Turns an error of the disk into an answer for the person, ``failure``."""

    def __init__(self, what: str) -> None:
        self._what = what
        self.failure: Response | None = None

    def __exit__(self, _kind: object, error: BaseException | None, _trace: object) -> bool:
        if not isinstance(error, OSError):
            return False
        log.error("%s: %s", self._what, error)
        self.failure = _plain(HTTPStatus.INTERNAL_SERVER_ERROR, "This could not be saved. See the log.")
        return True


@dataclass(frozen=True)
class _Wish:
    """What a person has chosen for an access token."""

    name: str
    rights: Rights


def _wish(fields: dict[str, list[str]], possible: Collection[str]) -> _Wish | None:
    """``None`` if something is missing or unknown. ``possible``: the repositories on the form."""
    name, api, mcp, budget = (fields.get(key, [""])[0].strip() for key in ("name", "api", "mcp", "budget"))
    names = None if "all" in fields else tuple(dict.fromkeys(fields.get("repository", ())))
    if (not name or len(name) > MAX_NAME or not name.isprintable() or not {api, mcp} <= set(LEVELS) or api == mcp == NONE
            or not re.fullmatch(r"[0-9]{1,5}(\.[0-9]{1,2})?", budget) or float(budget) > MAX_BUDGET or names == () or not set(names or ()) <= set(possible)):
        return None
    return _Wish(name, Rights(api, mcp, "security" in fields, names, float(budget)))


def _state_of(database: Path, *folders: Path) -> list[tuple[str, int, int]]:
    """Differs once the service or a person has changed something. Without a file, it is as if it were empty.

    @relation(REV-092, scope=function)
    """
    found = [database, database.with_name(f"{database.name}-wal")]
    for folder in folders:
        with contextlib.suppress(OSError):
            found += sorted(folder.iterdir())
    state = []
    for file in found:
        with contextlib.suppress(OSError):
            facts = file.stat()
            state.append((file.name, facts.st_mtime_ns, facts.st_size))
    return state


def _fields(body: bytes) -> dict[str, list[str]]:
    return parse_qs(body.decode("ascii", "replace"), keep_blank_values=True)


def _number(text: str) -> int | None:
    return int(text) if re.fullmatch(r"[0-9]{1,15}", text) else None


def _cookie(request: Request, name: str) -> str:
    return signin.from_cookies(request.headers.get("cookie", ""), name)


def _person(ways: SignIn, request: Request) -> str:
    return ways.person(_cookie(request, signin.SESSION))


def _language(request: Request) -> str:
    return "de" if web.is_german(request.headers.get("accept-language", "")) else "en"


def _html(text: str, status: HTTPStatus) -> Response:
    """Names of files can contain bytes that are no text."""
    return HTMLResponse(text.encode("utf-8", "backslashreplace"), status)


def _plain(status: HTTPStatus, text: str) -> Response:
    return PlainTextResponse(text, status)


def _unknown() -> Response:
    return _plain(HTTPStatus.BAD_REQUEST, "Unknown action.")


def _go(where: str, cookie: str = "") -> Response:
    return RedirectResponse(where, HTTPStatus.SEE_OTHER, {"Set-Cookie": cookie} if cookie else None)
