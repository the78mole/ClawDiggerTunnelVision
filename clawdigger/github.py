"""Reads from GitHub as a GitHub App. This module has no function that writes.

@relation(REV-019, scope=file)
"""

from __future__ import annotations

import json
import time
import urllib.error
import urllib.request
from collections.abc import Callable
from datetime import datetime
from typing import Any
from urllib.parse import quote, urlsplit

import jwt

from clawdigger.platform import Access, PlatformError, Pull
from clawdigger.settings import GITHUB

#: The token gets no more than this, even if the app has more rights.
PERMISSIONS = {"contents": "read", "metadata": "read", "pull_requests": "read"}
#: Also known to older versions of GitHub Enterprise Server.
API_VERSION = "2022-11-28"
_MAX_PAGES = 20

#: Method, address, headers and body of a request; gives the answer.
Send = Callable[[str, str, dict[str, str], bytes | None], Any]


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """A redirect would send the token to another address."""

    def redirect_request(self, *_args: Any, **_more: Any) -> None:
        return None


def send(method: str, address: str, headers: dict[str, str], body: bytes | None) -> Any:
    request = urllib.request.Request(address, data=body, headers=headers, method=method)
    try:
        with urllib.request.build_opener(_NoRedirect).open(request, timeout=30) as answer:
            return json.loads(answer.read())
    except urllib.error.HTTPError as error:
        try:
            text = json.loads(error.read()).get("message", "")
        except (ValueError, AttributeError, OSError):
            text = ""
        path = urlsplit(address).path
        hint = " (renamed or moved?)" if error.code in (301, 307, 308) else ""
        raise PlatformError(f"{method} {path}: {error.code} {text}{hint}", error.code) from error
    except (OSError, ValueError) as error:
        raise PlatformError(f"{method} {urlsplit(address).path}: {error}") from error


class GitHub:
    """``url`` is the address of the web page, of github.com or of an own GitHub Enterprise Server."""

    def __init__(self, url: str, app_id: int, private_key: str, send: Send = send) -> None:
        self._url = url
        self._api = "https://api.github.com" if url == GITHUB else f"{url}/api/v3"
        self._app_id = app_id
        self._key = private_key
        self._send = send
        self._tokens: dict[str, tuple[str, float]] = {}

    def access(self, repository: str) -> Access:
        return Access(f"{self._url}/{repository}.git", "x-access-token", self.token(repository))

    def token(self, repository: str) -> str:
        """A token that can only read this one repository. It is valid for an hour."""
        token, until = self._tokens.get(repository, ("", 0.0))
        if time.time() < until - 300:
            return token
        now = int(time.time())
        try:
            proof = jwt.encode({"iat": now - 60, "exp": now + 540, "iss": str(self._app_id)}, self._key, "RS256")
        except (ValueError, TypeError, jwt.PyJWTError) as error:
            raise PlatformError(f"the private key of the GitHub App is not usable: {error}") from error
        installation = self._call("GET", f"/repos/{repository}/installation", proof)
        body = {"repositories": [repository.split("/")[1]], "permissions": PERMISSIONS}
        answer = self._call("POST", f"/app/installations/{installation['id']}/access_tokens", proof, body)
        until = datetime.fromisoformat(answer["expires_at"]).timestamp()
        self._tokens[repository] = answer["token"], until
        return answer["token"]

    def open_pulls(self, repository: str) -> list[Pull]:
        found: list[Pull] = []
        for page in range(1, _MAX_PAGES + 1):
            items = self._get(repository, f"/pulls?state=open&sort=created&direction=desc&per_page=100&page={page}")
            found += [_pull(item) for item in items]
            if len(items) < 100:
                break
        return found

    def pull(self, repository: str, number: int) -> Pull:
        return _pull(self._get(repository, f"/pulls/{number}"))

    def newest_commit(self, repository: str, branch: str) -> str:
        return str(self._get(repository, f"/git/ref/heads/{quote(branch)}")["object"]["sha"])

    def group(self, repository: str, login: str, account: int) -> str:
        """Group of a person by the role in the repository. Without a clear answer: ``outside``.

        @relation(PROP-007, scope=function)
        """
        try:
            answer = self._get(repository, f"/collaborators/{quote(login, safe='')}/permission")
        except PlatformError as error:
            if error.status == 404:
                return "outside"
            raise
        if (answer.get("user") or {}).get("id") != account:
            return "outside"
        # Own roles of an organisation only show up in "permission" as what they are based on.
        role, permission = answer.get("role_name"), answer.get("permission")
        if role in ("admin", "maintain") or permission == "admin":
            return "maintainers"
        if role in ("write", "triage") or permission == "write":
            return "collaborators"
        return "outside"

    def _get(self, repository: str, path: str) -> Any:
        return self._call("GET", f"/repos/{repository}{path}", self.token(repository))

    def _call(self, method: str, path: str, token: str, body: dict[str, Any] | None = None) -> Any:
        headers = {"Accept": "application/vnd.github+json", "Authorization": f"Bearer {token}",
                   "User-Agent": "clawdigger", "X-GitHub-Api-Version": API_VERSION}
        return self._send(method, self._api + path, headers, json.dumps(body).encode() if body else None)


def _pull(item: dict[str, Any]) -> Pull:
    author = item.get("user") or {}
    return Pull(
        number=item["number"], head=item["head"]["sha"], base=item["base"]["sha"],
        base_branch=item["base"]["ref"], title=item["title"], body=item.get("body") or "",
        draft=bool(item.get("draft")), open=item["state"] == "open",
        author=author.get("login", ""), author_id=author.get("id", 0),
    )
