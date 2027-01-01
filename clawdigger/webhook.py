"""Receives webhooks of GitHub. This is the only part that the internet can reach.

It checks the signature and then only notes which repository the service should look at. Everything else the service
asks GitHub itself. So a webhook that arrives twice, late or in the wrong order does no harm.

@relation(REV-002, REV-123, scope=file)
"""

from __future__ import annotations

import hashlib
import hmac
import json
import logging
import re
import threading
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from clawdigger.logs import in_one_line
from clawdigger.settings import REPOSITORY, Settings, SettingsError
from clawdigger.wake import Wake

log = logging.getLogger("clawdigger")

PORT = 8081
PATH = "/webhook"

#: Bytes. GitHub sends up to 25 MB, but these events only contain a few texts of at most 65,536 characters.
MAX_BODY = 5 * 1024 * 1024

_MIN_SECRET = 32

#: Bodies that are in memory at the same time, and seconds that another request waits for its turn.
_PARALLEL = 8
_PATIENCE = 5

#: What can give the service something to do. All other events and actions are ignored.
_ACTIONS = {
    "pull_request": ("opened", "reopened", "closed", "synchronize", "edited", "ready_for_review", "converted_to_draft"),
    "issue_comment": ("created",),
    "pull_request_review_thread": ("resolved", "unresolved"),
}


def is_signed(secret: bytes, body: bytes, signature: str) -> bool:
    """@relation(REV-019, scope=function)"""
    expected = "sha256=" + hmac.new(secret, body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected.encode(), signature.encode("utf-8", "replace"))


def repository_of(event: str, body: bytes) -> str:
    """The repository at which the service should look, or an empty text if there is no reason to."""
    try:
        data = json.loads(body)
    except (ValueError, RecursionError):
        return ""
    if not isinstance(data, dict) or data.get("action") not in _ACTIONS.get(event, ()):
        return ""
    if event == "issue_comment":
        issue, sender = data.get("issue"), data.get("sender")
        # Comments of issues contain no commands, and those of bots are often from this service itself.
        if not (isinstance(issue, dict) and issue.get("pull_request")) or (
                isinstance(sender, dict) and sender.get("type") == "Bot"):
            return ""
    repository = data.get("repository")
    name = repository.get("full_name") if isinstance(repository, dict) else None
    return name if isinstance(name, str) else ""


def server(settings: Settings, secret: str, address: tuple[str, int]) -> ThreadingHTTPServer:
    """The server, not started yet."""
    if len(secret) < _MIN_SECRET:  # with an empty one, everybody could sign
        raise SettingsError(f"the secret of the webhook needs at least {_MIN_SECRET} characters")
    key = secret.encode()
    wake = Wake(settings.wake)
    turns = threading.BoundedSemaphore(_PARALLEL)
    names = {name.lower(): name for name in settings.repositories}

    class Handler(BaseHTTPRequestHandler):
        timeout = 10  # GitHub does not wait longer either
        server_version, sys_version = "ClawDigger", ""

        def do_POST(self) -> None:
            if self.path != PATH:
                return self._send(HTTPStatus.NOT_FOUND)
            length = self.headers.get("Content-Length", "")
            if not re.fullmatch(r"[0-9]{1,10}", length):
                return self._send(HTTPStatus.LENGTH_REQUIRED)
            if int(length) > MAX_BODY:
                log.warning("webhook refused: more than %d bytes", MAX_BODY)
                return self._send(HTTPStatus.REQUEST_ENTITY_TOO_LARGE)
            if not turns.acquire(timeout=_PATIENCE):
                log.warning("webhook refused: too many at once")
                return self._send(HTTPStatus.SERVICE_UNAVAILABLE)
            try:
                return self._receive(int(length))
            finally:
                turns.release()

        def _receive(self, length: int) -> None:
            signature = self.headers.get("X-Hub-Signature-256", "")
            # A request without a signature is refused before anything is read.
            body = self.rfile.read(length) if signature else b""
            if not is_signed(key, body, signature):
                log.warning("webhook refused: %s signature", "wrong" if signature else "no")
                return self._send(HTTPStatus.UNAUTHORIZED)
            event = self.headers.get("X-GitHub-Event", "")
            named = repository_of(event, body)
            # Others may be active because of the web page. Only the service knows that, and drops what does not matter.
            name = names.get(named.lower(), named)
            if not REPOSITORY.fullmatch(name):
                return self._send(HTTPStatus.OK, "nothing to do")
            try:
                wake.name(name)
            except OSError as error:
                log.error("%s: %s", in_one_line(name), error)
                return self._send(HTTPStatus.INTERNAL_SERVER_ERROR)
            log.info("%s: named by a webhook", in_one_line(name))
            return self._send(HTTPStatus.ACCEPTED, "the service looks at it")

        def _send(self, status: HTTPStatus, text: str = "") -> None:
            """GitHub shows the text at the delivery."""
            data = (text or status.phrase).encode()
            self.send_response(status)
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *_args: object) -> None:
            """No line for every request."""

    return ThreadingHTTPServer(address, Handler)
