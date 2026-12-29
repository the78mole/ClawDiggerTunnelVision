"""Command line of the service. So far it only reports its version."""

from __future__ import annotations

import argparse
from importlib.metadata import version


def main(argv: list[str] | None = None) -> int:
    """@relation(DEL-002, scope=function)"""
    parser = argparse.ArgumentParser(prog="clawdigger", description="Self-hosted reviewer for GitHub pull requests")
    parser.add_argument("--version", action="version", version=f"%(prog)s {version('clawdigger')}")
    parser.parse_args(argv)
    parser.print_help()
    return 0
