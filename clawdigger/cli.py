"""Command line of the service."""

from __future__ import annotations

import argparse
import getpass
import logging
import os
import re
import signal
import sys
import tempfile
import threading
import time
from collections.abc import Callable
from datetime import datetime
from functools import partial
from importlib.metadata import version
from pathlib import Path

from clawdigger import (
    analysers,
    checkers,
    limits,
    output,
    service,
    web,
    webhook,
)
from clawdigger.analysers import NotInstalledError, OutputError
from clawdigger.github import GitHub
from clawdigger.lists import Lists
from clawdigger.platform import Platform, PlatformError
from clawdigger.project import Newest, Stars
from clawdigger.provider import EFFORTS, PRICES, AnthropicProvider, ProviderError
from clawdigger.review import review
from clawdigger.settings import (
    GENERATED,
    PACKS,
    PRINCIPLES,
    ReviewSettings,
    Settings,
    SettingsError,
    installation,
)
from clawdigger.signin import MIN_PASSWORD, hash_of
from clawdigger.snapshot import Snapshot, SnapshotError
from clawdigger.store import Store, StoreError, plain
from clawdigger.vulnerabilities import Vulnerabilities

log = logging.getLogger("clawdigger")

CONFIG = Path(os.environ.get("CLAWDIGGER_CONFIG", "/etc/clawdigger/clawdigger.yml"))
_SAMPLES = ("a.py", "a.sh", ".github/workflows/a.yml", "Dockerfile", "a.js", "a.c", "a.cpp", "a.html", "a.json",
            "a.zsh", "a.ino", "a.vhd", "a.rs",
            "Cargo.lock")
_WORKFLOW = b"on: push\njobs: {a: {runs-on: ubuntu-latest, steps: [{run: echo}]}}\n"


def main(argv: list[str] | None = None) -> int:
    """@relation(DEL-002, scope=function)"""
    parser = argparse.ArgumentParser(prog="clawdigger", description="Self-hosted reviewer for GitHub pull requests")
    parser.add_argument("--version", action="version", version=f"%(prog)s {version('clawdigger')}")
    commands = parser.add_subparsers(dest="command")
    dry = commands.add_parser(
        "dry-run", help="review a change and write the result to local files only",
        description="Reviews the change between two commits. Publishes nothing. "
                    "Reads the API key from ANTHROPIC_API_KEY.",
    )
    dry.add_argument("--repo", type=Path, default=Path("."), help="local git repository (default: this folder)")
    dry.add_argument("--base", required=True, help="merge base with the target branch")
    dry.add_argument("--head", required=True, help="commit to review")
    dry.add_argument("--description", type=Path, help="file with title and description of the pull request")
    dry.add_argument("--model", choices=PRICES, default="claude-sonnet-5-6")
    dry.add_argument("--effort", choices=EFFORTS, default="medium")
    dry.add_argument("--max-cost", type=float, help="start no further call once this many dollars are spent")
    dry.add_argument("--language", default="English", help="language of the findings")
    dry.add_argument("--principles", nargs="*", choices=PRINCIPLES, default=list(PRINCIPLES), metavar="CODE",
                     help="clean code principles to check, such as DRY KISS (default: all). Without a code: none")
    dry.add_argument("--rules", nargs="*", choices=PACKS, default=ReviewSettings.rules, metavar="NAME",
                     help=f"additional rules: {', '.join(PACKS)} (default: {', '.join(ReviewSettings.rules)})")
    dry.add_argument("--output", type=Path, default=Path("clawdigger-review"), help="folder for the result")
    _add_service_commands(commands)
    args = parser.parse_args(argv)
    if args.command is None:
        parser.print_help()
        return 0
    if args.command == "dry-run":
        return _dry_run(args)
    try:
        return args.run(args)
    except (SettingsError, StoreError, PlatformError, OSError, ValueError) as error:
        print(f"clawdigger: {error}", file=sys.stderr)
        return 2


def _add_service_commands(commands: argparse._SubParsersAction) -> None:
    def add(name: str, run: Callable[[argparse.Namespace], int], text: str) -> argparse.ArgumentParser:
        command = commands.add_parser(name, help=text, description=text)
        command.set_defaults(run=run)
        if run not in (_checkers, _analysers, _password):
            command.add_argument("--config", type=Path, default=CONFIG, help=f"settings file (default: {CONFIG})")
        return command

    add("serve", _serve, "run the service: ask GitHub for pull requests and review them")
    behind = add("checkers", _checkers, "run the static analysers for the service")
    behind.add_argument("--socket", type=Path, required=True, help="Unix socket to listen on")
    behind.add_argument("--lists", type=Path, default=analysers.LISTS,
                        help="folder with the lists that they compare with (default: %(default)s)")
    add("analysers", _analysers, "test every static analyser of this computer")
    add("password", _password, "ask for a password and print the hash for web.sign_in.password in the settings")
    page = add("web", _web, "show reviews, queue, repositories and consumption on a web page")
    page.add_argument("--address", default="127.0.0.1", help="IP address to listen on (default: %(default)s)")
    page.add_argument("--port", type=int, default=web.PORT, help="port to listen on (default: %(default)s)")
    programs = add("api", _api, "answer programs (REST) and language models (MCP) that have an access token")
    programs.add_argument("--address", default="127.0.0.1", help="IP address to listen on (default: %(default)s)")
    programs.add_argument("--port", type=int, default=8082, help="port to listen on (default: %(default)s)")
    receiver = add("webhook", _webhook, "receive webhooks of GitHub and tell the service where to look")
    receiver.add_argument("--address", default="127.0.0.1", help="IP address to listen on (default: %(default)s)")
    receiver.add_argument("--port", type=int, default=webhook.PORT, help="port to listen on (default: %(default)s)")
    receiver.add_argument("--secret-file", type=Path, default=Path("/run/secrets/webhook-secret"),
                          help="file with the secret of the webhook (default: %(default)s)")
    add("status", _status, "show limits and the last jobs").add_argument(
        "--healthy", action="store_true", help="only tell by the exit code whether the service is alive")
    add("show", _show, "show the review of a job").add_argument("job", type=int)
    request = add("review", _request, "add a pull request to the queue")
    request.add_argument("pull", help="owner/name#number")
    add("publish", _publish, "write the finished review of a job to its pull request, without a new review").add_argument(
        "job", type=int)
    request.add_argument("--deep", action="store_true", help="the whole change again with the better model")
    request.add_argument("--force", action="store_true", help="start also if a limit is reached")


def _settings(args: argparse.Namespace) -> Settings:
    try:
        settings = installation(args.config.read_text(encoding="utf-8"))
    except (SettingsError, UnicodeDecodeError) as error:
        raise SettingsError(f"{args.config}, {error}") from error
    for entry in settings.unknown:
        log.warning("%s, line %d: left out, because this version does not know it: %s", args.config, *entry)
    return settings


def _store(settings: Settings) -> Store:
    path = settings.data / "clawdigger.sqlite3"
    if not path.exists():
        raise StoreError(f"{path} does not exist, the service has not run yet")
    return Store(path)


def _platform(settings: Settings) -> Platform:
    return GitHub(settings.url, settings.app_id, settings.private_key_file.read_text(encoding="utf-8"))


def _serve(args: argparse.Namespace) -> int:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s", stream=sys.stdout)
    settings = _settings(args)
    if settings.model_key_file:
        key = settings.model_key_file.read_text(encoding="utf-8").strip()
    else:
        key = os.environ.pop("ANTHROPIC_API_KEY", "")
    if not key:
        raise SettingsError("no API key: set anthropic.api_key_file or ANTHROPIC_API_KEY")
    settings.data.mkdir(parents=True, exist_ok=True)
    stop = threading.Event()
    for name in (signal.SIGTERM, signal.SIGINT):
        signal.signal(name, lambda *_: stop.set())
    service.serve(settings, _platform(settings), service.new_provider(key), stop)
    return 0


def _password(_args: argparse.Namespace) -> int:
    """@relation(REV-057, scope=function)"""
    password = getpass.getpass(f"New password, at least {MIN_PASSWORD} characters: ")
    if getpass.getpass("Once more: ") != password:
        raise ValueError("the two passwords are different")
    print(hash_of(password))
    return 0


def _web(args: argparse.Namespace) -> int:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s", stream=sys.stdout)
    # Only here, because the other containers do not need FastAPI in memory.
    from clawdigger import site

    site.serve(_settings(args), args.address, args.port, Stars(), Newest())
    return 0


def _api(args: argparse.Namespace) -> int:
    if sys.platform == "win32":  # see the dependencies in pyproject.toml
        raise SettingsError("the API does not run directly on Windows, only in its container")
    # Only here, because the other containers do not need these large packages in memory.
    from clawdigger import api

    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s", stream=sys.stdout)
    api.serve(_settings(args), args.address, args.port)
    return 0


def _webhook(args: argparse.Namespace) -> int:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s", stream=sys.stdout)
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    secret = args.secret_file.read_text(encoding="utf-8").strip()
    webhook.server(_settings(args), secret, (args.address, args.port)).serve_forever()
    return 0


def _checkers(args: argparse.Namespace) -> int:
    # The first process of a container ignores signals that it does not handle.
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    checkers.serve(args.socket, args.lists)
    return 0


def _analysers(_args: argparse.Namespace) -> int:
    """Starts each analyser once, because a program in its place says little."""
    failed = 0
    for analyser in analysers.ANALYSERS:
        path = next(path for path in _SAMPLES if analyser.applies(path))
        try:
            analysers.check_here(analyser, {path: _WORKFLOW if path.endswith(".yml") else b""})
            state = "works"
        except NotInstalledError:
            state = "not installed"
        except OutputError as error:
            state = f"failed: {error}"
        failed += state != "works"
        print(f"{analyser.name} ({path}): {state}")
    return 1 if failed else 0


def _status(args: argparse.Namespace) -> int:
    settings = _settings(args)
    store = _store(settings)
    now = time.time()
    if args.healthy:
        return 0 if store.is_alive(now, settings.poll_seconds) else 1
    for window in limits.windows(settings.limits, store.spent(), now):
        until = f", resets {_time(window.resets_at)}" if window.resets_at else ""
        print(f"{window.name}: {window.used:.2f} of {window.limit:.2f} ${until}")
    print()
    for job in store.jobs():
        found = store.review(job.id)
        more = f"{found['dollars']:.2f} $, {found['lines']} lines" if found else plain(job.reason)
        if job.state == "waiting":
            more = f"from {_time(job.ready_at)} {more}"
        post = store.post(job.id)
        if post and post["state"] != "done":
            more += f", not written ({post['state']}): {post['reason']}"
        print(f"{job.id:>5}  {job.repository}#{job.number}  {job.head[:10]}  {job.state}  {_clean(more)}")
    return 0


def _show(args: argparse.Namespace) -> int:
    store = _store(_settings(args))
    job, found = store.job(args.job), store.review(args.job)
    if job is None or found is None:
        print(f"clawdigger: job {args.job} has no review", file=sys.stderr)
        return 1
    print(f"{job.repository}#{job.number} {_clean(job.title)}\n\n{_clean(found['text'])}")
    return 0


def _request(args: argparse.Namespace) -> int:
    match = re.fullmatch(r"([^#\s]+)#([1-9]\d*)", args.pull)
    if not match:
        raise ValueError("give the pull request as owner/name#number")
    settings = _settings(args)
    store = _store(settings)
    asker = service.Service(settings, _platform(settings), store, service.new_provider(None))
    print(f"job {asker.request(match[1], int(match[2]), args.force, args.deep)}")
    return 0


def _publish(args: argparse.Namespace) -> int:
    settings = _settings(args)
    store = _store(settings)
    service.Service(settings, _platform(settings), store, service.new_provider(None)).publish(args.job)
    print(f"job {args.job} is written next, see the log of the service")
    return 0


def _time(at: float) -> str:
    return datetime.fromtimestamp(at).astimezone().strftime("%Y-%m-%d %H:%M")


def _clean(text: str) -> str:
    """Without control characters, with which a title could steer the terminal."""
    return "".join(c if c in "\n\t" or c.isprintable() else "?" for c in text)


def _dry_run(args: argparse.Namespace) -> int:
    """@relation(REV-023, scope=function)"""
    provider = None
    try:
        snapshot = Snapshot.open(args.repo, args.base, args.head, GENERATED)
        description = args.description.read_text(encoding="utf-8") if args.description else ""
        provider = AnthropicProvider(args.model, args.effort, args.max_cost)
        settings = ReviewSettings(language=args.language, clean_code=bool(args.principles),
                                  principles=tuple(args.principles), rules=tuple(args.rules))
        with tempfile.TemporaryDirectory(prefix="clawdigger-") as folder:
            found = Vulnerabilities(Lists(Path(folder)), partial(analysers.check_here, lists=Path(folder)))
            result = review(snapshot, provider, description, settings,
                            lambda shown: analysers.run(shown, packs=settings.rules), vulnerabilities=found)
    except (SnapshotError, OSError) as error:
        print(f"clawdigger: {error}", file=sys.stderr)
        return 2
    except ProviderError as error:
        print(f"clawdigger: {error}. It cost {error.usage.cost(provider.model):.2f} $.", file=sys.stderr)
        return 1
    try:
        output.write(result, args.output)
    except OSError as error:
        print(output.markdown(result))
        print(f"clawdigger: cannot write the result: {error}. The review cost {result.cost:.2f} $.",
              file=sys.stderr)
        return 2
    print(f"{len(result.findings)} findings, {len(result.dropped)} dropped, {result.cost:.2f} $. "
          f"See {args.output / 'review.md'}")
    return 0
