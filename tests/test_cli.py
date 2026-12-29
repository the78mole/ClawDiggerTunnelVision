"""Tests for the command line."""

from __future__ import annotations

import os
import subprocess
import sys
from importlib.metadata import version
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parent.parent


def test_reports_its_version() -> None:
    """@relation(DEL-002, scope=function)"""
    out = subprocess.run([sys.executable, "-m", "clawdigger", "--version"], check=True, capture_output=True, text=True)
    assert out.stdout.strip() == f"clawdigger {version('clawdigger')}"


@pytest.mark.parametrize("given, expected", [("1.2.3", "1.2.3"), ("", "0.0.0")])
def test_version_of_the_package_comes_from_the_workflow(given: str, expected: str) -> None:
    """@relation(DEL-002, scope=function)"""
    code = "import runpy; print(runpy.run_path('tools/package_version.py')['__version__'])"
    out = subprocess.run(
        [sys.executable, "-c", code],
        cwd=ROOT,
        env={**os.environ, "CLAWDIGGER_VERSION": given},
        check=True,
        capture_output=True,
        text=True,
    )
    assert out.stdout.strip() == expected
