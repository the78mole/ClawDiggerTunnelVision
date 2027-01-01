"""Who may use the web page: accounts of GitHub, and a name with a password for when GitHub is not available.

Sessions only stand in the memory of the web page, so a restart ends all of them. The token that GitHub gives for a
person is only used to ask for the number of the account, and then forgotten.

@relation(REV-057, scope=file)
"""

from __future__ import annotations

import base64
import binascii
import hashlib
import hmac
import json
import logging
import re
import secrets
import threading
import time
from collections.abc import Callable
from typing import Any
from urllib.parse import urlencode

from clawdigger.access import Creator
from clawdigger.control import Control
from clawdigger.github import API_VERSION, Send, api_of, send
from clawdigger.platform import PlatformError
from clawdigger.settings import GitHubSignIn, PasswordSignIn, Settings, SettingsError

log = logging.getLogger("clawdigger")

SESSION = "clawdigger-session"
STARTED = "clawdigger-github"  # cookie of the browser that has gone to GitHub
START = "/sign-in/github"
CALLBACK = f"{START}/callback"

LIFETIME = 24 * 3600  # seconds until a person has to sign in again
STARTED_LIFETIME = 600
MIN_PASSWORD = 12
#: After this many wrong passwords in a row, only one attempt per ``PAUSE`` seconds is checked.
FREE_ATTEMPTS = 5
PAUSE = 30

_TOKEN = re.compile(r"[A-Za-z0-9_-]{43}")


class SignInError(Exception):
    """Nobody was signed in. The text is one of ``web.py``, ``values`` fill its gaps."""

    def __init__(self, text: str, *values: object) -> None:
        super().__init__(text)
        self.text, self.values = text, values


def in_one_line(text: str) -> str:
    """For the log, so that no text from outside can look like a line of its own."""
    return text.replace("\r", " ").replace("\n", " ")


# Passwords -------------------------------------------------------------------


def _derive(password: str, salt: bytes) -> bytes:
    """Costs 64 MB and noticeable time, also for somebody who tries passwords (values of OWASP)."""
    return hashlib.scrypt(password.encode(), salt=salt, n=2**16, r=8, p=2, maxmem=2**27, dklen=32)


def hash_of(password: str) -> str:
    """What stands in the settings. ``v1`` names the parameters of ``_derive``. @relation(REV-124, scope=function)"""
    if len(password) < MIN_PASSWORD:
        raise ValueError(f"the password needs at least {MIN_PASSWORD} characters")
    salt = secrets.token_bytes(16)
    return ":".join(("v1", *(base64.urlsafe_b64encode(part).decode() for part in (salt, _derive(password, salt)))))


class _Password:
    def __init__(self, settings: PasswordSignIn, clock: Callable[[], float]) -> None:
        self._name = settings.name.encode()
        _, salt, expected = settings.hash.split(":")
        try:
            self._salt, self._expected = base64.urlsafe_b64decode(salt), base64.urlsafe_b64decode(expected)
        except binascii.Error as error:
            raise SettingsError("web.sign_in.password.hash is damaged, create it again with: clawdigger password") from error
        self._clock = clock
        self._lock = threading.Lock()  # one at a time, because each needs much memory
        self._wrong = 0
        self._next = 0.0

    def is_right(self, name: str, password: str) -> bool:
        """@relation(REV-124, scope=function)"""
        with self._lock:
            if self._clock() < self._next:
                raise SignInError("Too many wrong passwords. Wait {} seconds.", PAUSE)
            # Both are always compared, so that the time does not tell which one is wrong.
            right = hmac.compare_digest(_derive(password, self._salt), self._expected)
            right &= hmac.compare_digest(name.encode(), self._name)
            self._wrong = 0 if right else self._wrong + 1
            if self._wrong >= FREE_ATTEMPTS:
                self._next = self._clock() + PAUSE
            return right


# GitHub ----------------------------------------------------------------------


def _challenge(verifier: str) -> str:
    return base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).rstrip(b"=").decode()


class _GitHub:
    def __init__(self, settings: GitHubSignIn, url: str, address: str, control: Control, ask: Send) -> None:
        self._settings, self._url, self._control, self._ask = settings, url, control, ask
        self._secret = settings.client_secret_file.read_text(encoding="utf-8").strip()
        if not self._secret:
            raise SettingsError(f"{settings.client_secret_file} is empty")
        self._back = address + CALLBACK

    def start(self) -> tuple[str, str]:
        """The page of GitHub, and the cookie by which the browser is recognised when it comes back."""
        state, verifier = secrets.token_urlsafe(32), secrets.token_urlsafe(32)
        question = {"client_id": self._settings.client_id, "redirect_uri": self._back, "state": state,
                    "code_challenge": _challenge(verifier), "code_challenge_method": "S256", "allow_signup": "false"}
        return f"{self._url}/login/oauth/authorize?{urlencode(question)}", f"{state}.{verifier}"

    def finish(self, cookie: str, state: str, code: str) -> tuple[str, int]:
        """Name and number of the account, if it may sign in. @relation(REV-124, scope=function)"""
        expected, _, verifier = cookie.partition(".")
        if not (_TOKEN.fullmatch(expected) and _TOKEN.fullmatch(verifier)
                and hmac.compare_digest(expected.encode(), state.encode())):
            raise SignInError("This sign-in has expired. Please start again.")
        if not code:
            raise SignInError("GitHub has not confirmed the sign-in.")
        try:
            person = self._person(code, verifier)
        except PlatformError as error:
            log.error("sign-in with GitHub: %s", error)
            raise SignInError("GitHub has not confirmed the sign-in. The log of the web page says why.") from error
        number, name = person.get("id"), in_one_line(str(person.get("login")))
        if not (isinstance(number, int) and self._control.is_listed(self._settings.accounts, number, name)):
            log.warning("sign-in refused: GitHub account %s (%s), see web.sign_in.github.accounts", name, number)
            raise SignInError("The GitHub account {} may not sign in here. Its number is {}.", name, number)
        return name, number

    def _person(self, code: str, verifier: str) -> dict[str, Any]:
        body = urlencode({"client_id": self._settings.client_id, "client_secret": self._secret, "code": code,
                          "redirect_uri": self._back, "code_verifier": verifier}).encode()
        answer = self._ask("POST", f"{self._url}/login/oauth/access_token", {
            "Accept": "application/json", "Content-Type": "application/x-www-form-urlencoded",
            "User-Agent": "clawdigger"}, body)
        # GitHub also answers errors with the status 200.
        if not isinstance(answer, dict) or not isinstance(answer.get("access_token"), str):
            reason = answer.get("error") if isinstance(answer, dict) else None
            raise PlatformError(f"no token: {json.dumps(reason)}")
        person = self._ask("GET", f"{api_of(self._url)}/user", {
            "Accept": "application/vnd.github+json", "Authorization": f"Bearer {answer['access_token']}",
            "User-Agent": "clawdigger", "X-GitHub-Api-Version": API_VERSION}, None)
        if not isinstance(person, dict):
            raise PlatformError("the answer about the account is not readable")
        return person


# Sessions --------------------------------------------------------------------


class SignIn:
    """Without ``web.sign_in`` in the settings, ``needed`` is false and everybody may use the page."""

    def __init__(self, settings: Settings, clock: Callable[[], float] = time.time, ask: Send = send) -> None:
        self._clock = clock
        self.address = settings.web_address
        self._password = _Password(settings.password, clock) if settings.password else None
        self.github = (_GitHub(settings.github_sign_in, settings.url, settings.web_address, Control(settings.control), ask)
                       if settings.github_sign_in else None)
        self._sessions: dict[str, tuple[Creator, float]] = {}

    @property
    def needed(self) -> bool:
        return self.has_password or self.github is not None

    @property
    def has_password(self) -> bool:
        return self._password is not None

    def person(self, token: str) -> str:
        """Who has this session, or an empty text."""
        creator = self.creator(token)
        return creator.name if creator else ""

    def creator(self, token: str) -> Creator | None:
        """The same person with the number of the account, as access tokens remember them.

        @relation(REV-050, scope=function)
        """
        person, until = self._sessions.get(token, (None, 0.0))
        return person if self._clock() < until else None

    def by_password(self, name: str, password: str) -> str:
        """A new session."""
        if self._password is None or not self._password.is_right(name, password):
            log.warning("sign-in refused: wrong name or password")
            raise SignInError("The name or the password is wrong.")
        return self.begin(name)

    def begin(self, name: str, number: int = 0) -> str:
        """``number`` is that of the GitHub account, 0 without one. @relation(REV-124, scope=function)"""
        now = self._clock()
        for token, (_, until) in list(self._sessions.items()):
            if until <= now:
                self._sessions.pop(token, None)
        token = secrets.token_urlsafe(32)
        self._sessions[token] = Creator(name, number), now + LIFETIME
        log.info("%s has signed in", in_one_line(name))
        return token

    def end(self, token: str) -> None:
        self._sessions.pop(token, None)


def cookie(name: str, value: str, lifetime: int, encrypted: bool) -> str:
    """Scripts cannot read it, and other web pages cannot send forms with it.

    ``Lax``, because with ``Strict`` the browser would not send it on the way back from GitHub.
    """
    return f"{name}={value}; Path=/; Max-Age={lifetime}; HttpOnly; SameSite=Lax" + ("; Secure" if encrypted else "")


def from_cookies(header: str, name: str) -> str:
    for part in header.split(";"):
        key, _, value = part.strip().partition("=")
        if key == name:
            return value
    return ""
