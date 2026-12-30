"""Command line of the service. So far there is only the dry run."""

from __future__ import annotations

import argparse
import sys
from importlib.metadata import version
from pathlib import Path

from clawdigger import output
from clawdigger.provider import EFFORTS, PRICES, AnthropicProvider, ProviderError
from clawdigger.review import review
from clawdigger.settings import GENERATED, PRINCIPLES, ReviewSettings
from clawdigger.snapshot import Snapshot, SnapshotError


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
    dry.add_argument("--output", type=Path, default=Path("clawdigger-review"), help="folder for the result")
    args = parser.parse_args(argv)
    if args.command is None:
        parser.print_help()
        return 0
    return _dry_run(args)


def _dry_run(args: argparse.Namespace) -> int:
    """@relation(REV-023, scope=function)"""
    provider = None
    try:
        snapshot = Snapshot.open(args.repo, args.base, args.head, GENERATED)
        description = args.description.read_text(encoding="utf-8") if args.description else ""
        provider = AnthropicProvider(args.model, args.effort, args.max_cost)
        settings = ReviewSettings(language=args.language, clean_code=bool(args.principles),
                                  principles=tuple(args.principles))
        result = review(snapshot, provider, description, settings)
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
