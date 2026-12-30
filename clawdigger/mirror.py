"""Local copies of the repositories, only as git objects and never checked out."""

from __future__ import annotations

import base64
import os
import subprocess
from pathlib import Path

from clawdigger.platform import Access

TIMEOUT = 1800


class MirrorError(Exception):
    """git could not deliver the commits."""


def fetch(folder: Path, access: Access, commits: list[str]) -> Path:
    """Fetches the commits with their history. Gives the folder of the bare repository."""
    if not (folder / "HEAD").exists():
        folder.mkdir(parents=True, exist_ok=True)
        _git(folder, {}, "init", "-q", "--bare")
    missing = [sha for sha in dict.fromkeys(commits) if not _has(folder, sha)]
    if missing:
        # The token is neither in the arguments, which every process can see, nor in a file.
        login = base64.b64encode(f"{access.user}:{access.token}".encode()).decode()
        secret = {"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": f"http.{access.address}.extraHeader",
                  "GIT_CONFIG_VALUE_0": f"Authorization: Basic {login}"}
        _git(folder, secret, "fetch", "-q", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
             access.address, *(f"+{sha}:refs/commits/{sha}" for sha in missing))
    return folder


def merge_base(folder: Path, target: str, head: str) -> str:
    return _git(folder, {}, "merge-base", target, head)


def _has(folder: Path, sha: str) -> bool:
    """Whether the commit was fetched completely, with its history."""
    try:
        _git(folder, {}, "show-ref", "--verify", "--quiet", f"refs/commits/{sha}")
    except MirrorError:
        return False
    return True


def _git(folder: Path, extra: dict[str, str], *args: str) -> str:
    # git does not need the other variables, above all no keys.
    keep = {name: os.environ[name] for name in ("PATH", "HOME", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy",
                                                "SSL_CERT_FILE", "GIT_SSL_CAINFO") if name in os.environ}
    environment = {**keep, "GIT_TERMINAL_PROMPT": "0", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull,
                   "LC_ALL": "C", **extra}
    try:
        result = subprocess.run(["git", "-C", str(folder), "-c", "core.hooksPath=/dev/null", *args],
                                capture_output=True, text=True, errors="replace", check=False, timeout=TIMEOUT,
                                env=environment)
    except subprocess.TimeoutExpired as error:
        raise MirrorError(f"git {args[0]} took longer than {TIMEOUT} s") from error
    if result.returncode:
        raise MirrorError(f"git {args[0]}: {result.stderr.strip()[:500] or f'exit code {result.returncode}'}")
    return result.stdout.strip()
