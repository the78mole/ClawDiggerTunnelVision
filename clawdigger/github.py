"""Talks to GitHub as a GitHub App. It writes comments and reviews, closes conversations, approves and
proposes the settings file of a repository, nothing else.

@relation(REV-019, scope=file)
"""

from __future__ import annotations

import base64
import json
import re
import time
import urllib.error
import urllib.request
from collections.abc import Callable
from datetime import datetime
from typing import Any
from urllib.parse import quote, urlsplit

import jwt

from clawdigger.platform import (
    Access,
    Approval,
    Check,
    Conversation,
    Placed,
    PlatformError,
    Post,
    Pull,
    Remark,
    Spoken,
)
from clawdigger.settings import GITHUB, REPOSITORY

#: The token gets no more than this, even if the app has more rights.
PERMISSIONS = {"contents": "read", "metadata": "read", "pull_requests": "read"}
#: Only for the few requests that write comments. git and all other requests get the token above.
WRITING = {"metadata": "read", "pull_requests": "write"}
#: GitHub closes conversations only for those who may write code. The service also needs these rights to propose
#: the settings file of a repository. This token is used for nothing else.
CLOSING = {"contents": "write", "metadata": "read", "pull_requests": "write"}
#: For GitHub, a reaction to a comment belongs to the issues, also in a pull request. Also for issues themselves.
REACTING = {"issues": "write", "metadata": "read"}
#: For a reaction in a pull request, if ``WRITING`` is not enough. GitHub only documents "issues" for it, but refuses
#: that alone there.
SEEING = REACTING | {"pull_requests": "write"}
#: Only for the entry among the checks of a commit.
CHECKING = {"checks": "write", "metadata": "read"}
#: For the results of others, before an approval.
READING_CHECKS = {"checks": "read", "metadata": "read"}
READING_STATUSES = {"metadata": "read", "statuses": "read"}
#: What the end of a check or of a workflow means. Everything else has failed or needs a person.
_ENDS = {"success": "passed", "neutral": "skipped", "skipped": "skipped"}
_HUNK = re.compile(r"@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@")
#: Also known to older versions of GitHub Enterprise Server.
API_VERSION = "2022-11-28"
#: REST does not know conversations.
_CONVERSATIONS = """query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { reviewThreads(first: 100, after: $after) {
    pageInfo { hasNextPage endCursor }
    nodes { id isResolved resolvedBy { login } comments(first: 1) { totalCount nodes { url } } } } } } }"""
_CLOSE = "mutation($id: ID!) { resolveReviewThread(input: {threadId: $id}) { thread { isResolved } } }"
_MAX_PAGES = 20

#: Method, address, headers and body of a request; gives the answer.
Send = Callable[[str, str, dict[str, str], bytes | None], Any]


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """A redirect would send the token to another address."""

    def redirect_request(self, *_args: Any, **_more: Any) -> None:
        return None


def send(method: str, address: str, headers: dict[str, str], body: bytes | None) -> Any:
    request = urllib.request.Request(address, data=body, headers=headers, method=method)  # noqa: S310 (settings: https)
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
        # GitHub also uses 403 when there were too many requests, which has nothing to do with rights.
        limited = error.code == 403 and (error.headers.get("Retry-After") or "rate limit" in str(text).lower()
                                         or error.headers.get("X-RateLimit-Remaining") == "0")
        raise PlatformError(f"{method} {path}: {error.code} {text}{hint}", 429 if limited else error.code) from error
    except (OSError, ValueError) as error:
        raise PlatformError(f"{method} {urlsplit(address).path}: {error}") from error


def api_of(url: str) -> str:
    """The address of the API that belongs to the web page ``url``."""
    return "https://api.github.com" if url == GITHUB else f"{url}/api/v3"


class GitHub:
    """``url`` is the address of the web page, of github.com or of an own GitHub Enterprise Server."""

    def __init__(self, url: str, app_id: int, private_key: str, send: Send = send) -> None:
        self._url = url
        self._api = api_of(url)
        self._graphql = "https://api.github.com/graphql" if url == GITHUB else f"{url}/api/graphql"
        self._app_id = app_id
        self._key = private_key
        self._send = send
        self._tokens: dict[tuple[str, str], tuple[str, float]] = {}
        self._name = ""

    def access(self, repository: str) -> Access:
        return Access(f"{self._url}/{repository}.git", "x-access-token", self.token(repository))

    def token(self, repository: str, permissions: dict[str, str] = PERMISSIONS) -> str:
        """A token for this one repository with no more than these rights. It is valid for an hour."""
        kind = json.dumps(permissions)
        token, until = self._tokens.get((repository, kind), ("", 0.0))
        if time.time() < until - 300:
            return token
        proof = self._proof()
        installation = self._call("GET", f"/repos/{repository}/installation", proof)
        body = {"repositories": [repository.split("/")[1]], "permissions": permissions}
        answer = self._call("POST", f"/app/installations/{installation['id']}/access_tokens", proof, body)
        until = datetime.fromisoformat(answer["expires_at"]).timestamp()
        self._tokens[repository, kind] = answer["token"], until
        return answer["token"]

    def _proof(self) -> str:
        """Shows for some minutes that the request comes from the app."""
        now = int(time.time())
        try:
            return jwt.encode({"iat": now - 60, "exp": now + 540, "iss": str(self._app_id)}, self._key, "RS256")
        except (ValueError, TypeError, jwt.PyJWTError) as error:
            raise PlatformError(f"the private key of the GitHub App is not usable: {error}") from error

    def installed(self) -> dict[str, str]:
        """@relation(REV-085, scope=function)"""
        found = {}
        for installation in self._all("/app/installations?", self._proof()):
            if installation.get("suspended_at"):
                continue
            token = self._call("POST", f"/app/installations/{installation['id']}/access_tokens", self._proof(),
                               {"permissions": {"metadata": "read"}})["token"]
            for item in self._all("/installation/repositories?", token, "repositories"):
                if REPOSITORY.fullmatch(item["full_name"]):
                    found[item["full_name"]] = item["default_branch"]
        return found

    def _all(self, path: str, token: str, key: str = "") -> list[dict[str, Any]]:
        """All pages of a list. With ``key``, it is inside of an object."""
        found: list[dict[str, Any]] = []
        for page in range(1, _MAX_PAGES + 1):
            answer = self._call("GET", f"{path}per_page=100&page={page}", token)
            items = answer[key] if key else answer
            found += items
            if len(items) < 100:
                break
        return found

    def open_pulls(self, repository: str) -> list[Pull]:
        return [_pull(item) for item in self._pages(repository, "/pulls?state=open&sort=created&direction=desc&")]

    def _pages(self, repository: str, path: str) -> list[dict[str, Any]]:
        return self._all(f"/repos/{repository}{path}", self.token(repository))

    def pull(self, repository: str, number: int) -> Pull:
        return _pull(self._get(repository, f"/pulls/{number}"))

    def file(self, repository: str, path: str) -> str | None:
        try:
            item = self._get(repository, f"/contents/{quote(path)}")
        except PlatformError as error:
            if error.status == 404:
                return None
            raise
        if not isinstance(item, dict) or item.get("type") != "file":
            return None
        return base64.b64decode(item["content"]).decode(errors="replace")

    def newest_commit(self, repository: str, branch: str) -> str:
        return str(self._get(repository, f"/git/ref/heads/{quote(branch)}")["object"]["sha"])

    def default_commit(self, repository: str) -> str:
        return str(self._get(repository, "/commits/HEAD")["sha"])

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

    # Comments and reviews ------------------------------------------------

    def own_name(self) -> str:
        if not self._name:
            self._name = f"{self._call('GET', '/app', self._proof())['slug']}[bot]"
        return self._name

    def comments(self, repository: str, number: int) -> list[Post]:
        return [_post(item) for item in self._pages(repository, f"/issues/{number}/comments?")]

    def spoken(self, repository: str, since: str) -> list[Spoken]:
        found = []
        for item in self._pages(repository, f"/issues/comments?sort=updated&direction=asc&since={quote(since)}&"):
            match = re.search(r"/pull/(\d+)#", item.get("html_url") or "")
            found.append(Spoken(**vars(_post(item)), number=int(match[1]) if match else 0,
                                author_id=(item.get("user") or {}).get("id", 0),
                                created=item["created_at"], updated=item["updated_at"]))
        return found

    def reviews(self, repository: str, number: int) -> list[Post]:
        return [_post(item) for item in self._pages(repository, f"/pulls/{number}/reviews?")]

    def remarks(self, repository: str, number: int) -> list[Placed]:
        return [Placed(**vars(_post(item)), path=item["path"], line=item.get("original_line") or 0)
                for item in self._pages(repository, f"/pulls/{number}/comments?")]

    def conversations(self, repository: str, number: int) -> dict[int, Conversation]:
        owner, name = repository.split("/")
        found: dict[int, Conversation] = {}
        after = None
        for _ in range(_MAX_PAGES):
            answer = self._ask(self.token(repository), _CONVERSATIONS, owner=owner, name=name, number=number, after=after)
            try:
                threads = answer["data"]["repository"]["pullRequest"]["reviewThreads"]
                for thread in threads["nodes"]:
                    if comments := thread["comments"]["nodes"]:
                        by = (thread["resolvedBy"] or {}).get("login", "")
                        found[int(comments[0]["url"].rpartition("discussion_r")[2])] = Conversation(
                            thread["id"], thread["isResolved"], by, thread["comments"]["totalCount"] > 1)
                page = threads["pageInfo"]
            except (KeyError, TypeError, ValueError) as error:
                raise PlatformError(f"no usable answer about conversations: {str(answer)[:300]}") from error
            if not page["hasNextPage"]:
                break
            after = page["endCursor"]
        return found

    def close_conversation(self, repository: str, conversation: str) -> None:
        """@relation(REV-041, PROP-015, scope=function)"""
        token = self._token_for(repository, CLOSING, "Contents", 403)
        answer = self._ask(token, _CLOSE, id=conversation)
        if errors := answer.get("errors"):
            limited = any(isinstance(error, dict) and error.get("type") == "RATE_LIMITED" for error in errors)
            raise PlatformError(f"the conversation stays open: {str(errors)[:300]}", 429 if limited else 403)

    def _ask(self, token: str, query: str, **variables: Any) -> Any:
        """GraphQL also answers errors with the status 200."""
        return self._call("POST", "", token, {"query": query, "variables": variables}, self._graphql)

    def visible_lines(self, repository: str, base: str, head: str) -> dict[str, set[int]]:
        files = self._get(repository, f"/compare/{base}...{head}?per_page=1").get("files") or []
        return {item["filename"]: _visible(item.get("patch") or "") for item in files}

    def write_comment(self, repository: str, number: int, text: str, replaces: int | None) -> None:
        method, path = ("PATCH", f"comments/{replaces}") if replaces else ("POST", f"{number}/comments")
        self._write(repository, method, f"/issues/{path}", {"body": text})

    def rewrite_remark(self, repository: str, remark: int, text: str) -> None:
        self._write(repository, "PATCH", f"/pulls/comments/{remark}", {"body": text})

    def rewrite_review(self, repository: str, number: int, review: int, text: str) -> None:
        self._write(repository, "PUT", f"/pulls/{number}/reviews/{review}", {"body": text})

    def write_file_remark(self, repository: str, number: int, commit: str, remark: Remark) -> None:
        # Not together with the review: there GitHub only takes comments on lines.
        self._write(repository, "POST", f"/pulls/{number}/comments",
                    {"body": remark.text, "path": remark.path, "commit_id": commit, "subject_type": "file"})

    def write_review(self, repository: str, number: int, commit: str | None, text: str, remarks: list[Remark]) -> None:
        """The event is always ``COMMENT``. Only ``approve`` gives an approval.

        @relation(REV-012, scope=function)
        """
        comments = [{"path": remark.path, "line": remark.line, "side": "RIGHT", "body": remark.text}
                    for remark in remarks]
        self._write(repository, "POST", f"/pulls/{number}/reviews",
                    {"event": "COMMENT", "body": text, "comments": comments} | ({"commit_id": commit} if commit else {}))

    # Approvals -----------------------------------------------------------

    def approvals(self, repository: str, number: int) -> list[Approval]:
        # GitHub does not tell what a dismissed review was before.
        return [Approval(**vars(_post(item)), commit=item.get("commit_id") or "", stands=item["state"] == "APPROVED")
                for item in self._every(repository, f"/pulls/{number}/reviews?") if item["state"] in ("APPROVED", "DISMISSED")]

    def approve(self, repository: str, number: int, commit: str, text: str) -> None:
        """@relation(REV-012, scope=function)"""
        self._write(repository, "POST", f"/pulls/{number}/reviews", {"event": "APPROVE", "body": text, "commit_id": commit})

    def dismiss(self, repository: str, number: int, review: int, reason: str) -> None:
        self._write(repository, "PUT", f"/pulls/{number}/reviews/{review}/dismissals", {"message": reason})

    def merge_base(self, repository: str, branch: str, head: str) -> str:
        return str(self._get(repository, f"/compare/{quote(branch)}...{head}?per_page=1")["merge_base_commit"]["sha"])

    def changed_files(self, repository: str, number: int) -> list[str]:
        return [name for item in self._every(repository, f"/pulls/{number}/files?")
                for name in (item["filename"], item.get("previous_filename")) if name]

    def ci(self, repository: str, commit: str) -> dict[str, str]:
        """@relation(REV-011, scope=function)"""
        checks = self._token_for(repository, READING_CHECKS, "Checks", 403)
        path = f"/commits/{commit}"
        found = {}
        for suite in self._every(repository, f"{path}/check-suites?", checks, "check_suites"):
            app = suite.get("app") or {}
            # GitHub adds an empty one for every app that may write checks. It waits for ever.
            if app.get("id") == self._app_id or (not suite["latest_check_runs_count"] and app.get("slug") != "github-actions"):
                continue
            # Jobs that need others only appear once those are finished. The suite knows of them.
            if suite["status"] != "completed" or not suite["latest_check_runs_count"]:
                found[f"suite {suite['id']} of {app.get('slug')}"] = _state(suite)
        runs = [run for run in self._every(repository, f"{path}/check-runs?", checks, "check_runs")
                if (run.get("app") or {}).get("id") != self._app_id]
        for run in runs:
            # A newer push or event cancels a workflow and starts it again, both for the same commit.
            again = run["conclusion"] == "cancelled" and any(
                other["id"] > run["id"] and other["name"] == run["name"] and other.get("app") == run.get("app")
                for other in runs)
            if not again:
                found[f"{run['name']} ({run['id']})"] = _state(run)
        for status in self._every(repository, f"{path}/status?", self._statuses_token(repository), "statuses"):
            found[f"status {status['context']}"] = {"success": "passed", "pending": "running"}.get(status["state"], "failed")
        return found

    def _statuses_token(self, repository: str) -> str:
        """Without the right, the usual token has to do. If it does not, the error of GitHub tells so."""
        try:
            return self.token(repository, READING_STATUSES)
        except PlatformError as error:
            if error.status != 422:
                raise
            return self.token(repository)

    def _every(self, repository: str, path: str, token: str = "", key: str = "") -> list[dict[str, Any]]:
        """All entries, or an error if there are too many. An approval must not overlook one."""
        found = self._all(f"/repos/{repository}{path}", token or self.token(repository), key)
        if len(found) >= 100 * _MAX_PAGES:
            raise PlatformError(f"{path.rstrip('?')} in {repository} has too many entries for an approval", 422)
        return found

    def mark_seen(self, repository: str, comment: int) -> None:
        """A second time changes nothing.

        @relation(REV-043, scope=function)
        """
        path = f"/issues/comments/{comment}/reactions"
        try:
            self._write(repository, "POST", path, {"content": "eyes"})
        except PlatformError as error:
            if error.status != 403:
                raise
            token = self._token_for(repository, SEEING, "Issues", 403)
            self._call("POST", f"/repos/{repository}{path}", token, {"content": "eyes"})

    def show_check(self, repository: str, head: str, job: int, run: int | None, address: str, check: Check) -> int:
        """@relation(REV-044, scope=function)"""
        token = self._token_for(repository, CHECKING, "Checks", 403)
        # GitHub sets the status "completed" itself.
        state = {"conclusion": check.conclusion} if check.conclusion else {"status": check.status}
        body = {"name": "ClawDigger", "external_id": str(job), "details_url": address,
                "output": {"title": check.title, "summary": check.summary}} | state
        path = f"/repos/{repository}/check-runs"
        if run:
            self._call("PATCH", f"{path}/{run}", token, body)
            return run
        return self._call("POST", path, token, body | {"head_sha": head})["id"]

    def write_issue(self, repository: str, title: str, text: str, mark: str, number: int) -> int:
        """@relation(REV-053, scope=function)"""
        token = self._token_for(repository, REACTING, "Issues", 403)
        path = f"/repos/{repository}/issues"
        if not number:
            recent = self._call("GET", f"{path}?state=all&sort=created&direction=desc&per_page=100", token)
            own = self.own_name()
            number = next((post.id for post in (_post(item | {"id": item["number"]}) for item in recent)
                           if post.author == own and post.text.startswith(mark)), 0)
        body = {"title": title, "body": text}
        if number:
            self._call("PATCH", f"{path}/{number}", token, body)
            return number
        return self._call("POST", path, token, body)["number"]

    def write_advisory(self, repository: str, title: str, text: str, mark: str, severity: str) -> str:
        """@relation(REV-053, PROP-018, scope=function)"""
        granted = self._call("GET", f"/repos/{repository}/installation", self._proof()).get("permissions") or {}
        # GitHub does not document the name of this right for tokens, but tells it once somebody has given it.
        right = next((name for name, access in granted.items() if name.endswith("advisories") and access == "write"), "")
        if not right:
            raise PlatformError("the GitHub App has no permission \"Repository security advisories: Read and write\" in "
                                f"{repository}", 403)
        token = self.token(repository, {"metadata": "read", right: "write"})
        path = f"/repos/{repository}/security-advisories"
        for item in self._call("GET", f"{path}?state=draft&sort=created&direction=desc&per_page=100", token):
            if (item.get("description") or "").startswith(mark):
                return item["html_url"]
        name = {"ecosystem": "other", "name": repository.split("/")[1]}
        return self._call("POST", path, token, {"summary": title, "description": text, "severity": severity,
                                                "vulnerabilities": [{"package": name}]})["html_url"]

    def propose_file(self, repository: str, path: str, text: str, branch: str, title: str, body: str) -> str:
        """Goes on where an interrupted attempt has stopped. @relation(REV-087, scope=function)"""
        token = self._token_for(repository, CLOSING, "Contents\" and \"Pull requests", 403)
        where = f"/repos/{repository}"
        owner = quote(repository.split("/")[0])
        if before := self._call("GET", f"{where}/pulls?head={owner}:{quote(branch, safe='')}&state=all", token):
            return before[0]["html_url"]
        target = self._call("GET", where, token)["default_branch"]
        try:
            self._call("GET", f"{where}/git/ref/heads/{quote(branch)}", token)
        except PlatformError as error:
            if error.status != 404:
                raise
            commit = self._call("GET", f"{where}/git/ref/heads/{quote(target)}", token)["object"]["sha"]
            self._call("POST", f"{where}/git/refs", token, {"ref": f"refs/heads/{branch}", "sha": commit})
        try:
            self._call("GET", f"{where}/contents/{quote(path)}?ref={quote(branch, safe='')}", token)
        except PlatformError as error:
            if error.status != 404:
                raise
            self._call("PUT", f"{where}/contents/{quote(path)}", token, {
                "message": title, "content": base64.b64encode(text.encode()).decode(), "branch": branch})
        return self._call("POST", f"{where}/pulls", token,
                          {"title": title, "head": branch, "base": target, "body": body})["html_url"]

    def _write(self, repository: str, method: str, path: str, body: dict[str, Any]) -> None:
        token = self._token_for(repository, WRITING, "Pull requests")
        self._call(method, f"/repos/{repository}{path}", token, body)

    def _token_for(self, repository: str, permissions: dict[str, str], name: str, status: int = 0) -> str:
        """Like ``token``, but the error for a missing permission names it and has this status."""
        try:
            return self.token(repository, permissions)
        except PlatformError as error:
            if error.status != 422:
                raise
            raise PlatformError(f"the GitHub App has no permission \"{name}: Read and write\" in {repository} ({error})",
                                status) from error

    def _get(self, repository: str, path: str) -> Any:
        return self._call("GET", f"/repos/{repository}{path}", self.token(repository))

    def _call(self, method: str, path: str, token: str, body: dict[str, Any] | None = None,
              address: str = "") -> Any:
        headers = {"Accept": "application/vnd.github+json", "Authorization": f"Bearer {token}",
                   "User-Agent": "clawdigger", "X-GitHub-Api-Version": API_VERSION}
        return self._send(method, address or self._api + path, headers, json.dumps(body).encode() if body else None)


def _post(item: dict[str, Any]) -> Post:
    return Post(item["id"], (item.get("user") or {}).get("login", ""), item.get("body") or "")


def _state(item: dict[str, Any]) -> str:
    """Of a check or of a workflow."""
    return _ENDS.get(item["conclusion"] or "", "failed") if item["status"] == "completed" else "running"


def _visible(patch: str) -> set[int]:
    lines, number = set(), 0
    for line in patch.split("\n"):
        if match := _HUNK.match(line):
            number = int(match[1])
        elif line.startswith(("+", " ")):
            lines.add(number)
            number += 1
    return lines


def _pull(item: dict[str, Any]) -> Pull:
    author = item.get("user") or {}
    source, target = ((item[side].get("repo") or {}).get("id") for side in ("head", "base"))
    return Pull(
        number=item["number"], head=item["head"]["sha"], base=item["base"]["sha"],
        base_branch=item["base"]["ref"], title=item["title"], body=item.get("body") or "",
        draft=bool(item.get("draft")), open=item["state"] == "open",
        author=author.get("login", ""), author_id=author.get("id", 0),
        fork=source is None or source != target,  # there is no source if the fork was deleted
    )
