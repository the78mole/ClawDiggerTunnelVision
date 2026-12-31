"""Compares the packages in ``Cargo.lock`` with the published list of vulnerabilities in Rust packages.

The list belongs to the RustSec project (CC0, entries taken over from GitHub: CC BY 4.0).

Runs as a program of its own, so that a hostile file can only end this process:
``python -I rustsec.py LIST FILE...`` prints one JSON object per package with a known vulnerability, see
``vulnerabilities.Hit``. Nothing from ``Cargo.lock`` is executed or compiled.

@relation(REV-078, scope=file)
"""

from __future__ import annotations

import io
import json
import re
import sys
import tarfile
import tomllib
import zlib
from dataclasses import dataclass
from pathlib import Path, PurePosixPath

MAX_UNPACKED = 200_000_000
MAX_LOCK = 5_000_000


@dataclass(frozen=True)
class Advisory:
    id: str
    title: str
    patched: tuple[str, ...]
    unaffected: tuple[str, ...] = ()
    unsound: bool = False
    systems: tuple[str, ...] = ()
    aliases: tuple[str, ...] = ()

    def affects(self, version: str) -> bool:
        return not any(matches(version, wanted) for wanted in (*self.patched, *self.unaffected))


# Versions ------------------------------------------------------------------

_VERSION = re.compile(r"(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?")
_BOUND = re.compile(r"(>=|<=|>|<|=|\^|~)?\s*(\S+)")
_Order = tuple[int, int, int, tuple]


def _order(text: str) -> tuple[_Order, int]:
    """What versions are sorted by, and how many of the three numbers are given."""
    match = _VERSION.fullmatch(text)
    if match is None:
        raise ValueError(f"no version: {text[:50]}")
    numbers = [int(part) for part in match.group(1, 2, 3) if part is not None]
    # Before the release come its trial versions. In them, numbers come before words.
    trial = tuple((0, int(part), "") if part.isdigit() else (1, 0, part) for part in (match[4] or "").split(".") if part)
    major, minor, patch = numbers + [0] * (3 - len(numbers))
    return (major, minor, patch, (0, trial) if trial else (1, ())), len(numbers)


def _next(low: _Order, given: int, sign: str) -> _Order:
    """The first version that ``^`` or ``~`` or an incomplete ``=`` does not cover any more."""
    numbers = low[:3]
    if sign == "^":
        place = next((place for place in range(given) if numbers[place]), given - 1)
    else:
        place = min(given, 2 if sign == "~" else 3) - 1
    major, minor, patch = [*numbers[:place], numbers[place] + 1, *[0] * (2 - place)]
    return major, minor, patch, (0, ())  # also before its trial versions


def matches(version: str, wanted: str) -> bool:
    """Whether a version fits a requirement such as ``>= 1.2, < 2``."""
    own = _order(version)[0]
    for part in wanted.split(","):
        match = _BOUND.fullmatch(part.strip())
        if match is None:
            raise ValueError(f"no requirement: {wanted[:50]}")
        sign, (bound, given) = match[1] or "^", _order(match[2])
        fits = {">=": own >= bound, ">": own > bound, "<": own < bound, "<=": own <= bound}.get(sign)
        if fits is None:
            fits = bound <= own < _next(bound, given, sign) if sign != "=" or given < 3 else own == bound
        if not fits:
            return False
    return True


# The list ------------------------------------------------------------------

def read(data: bytes) -> dict[str, list[Advisory]]:
    """The entries by package. Those that only say that nobody maintains a package are left out."""
    found: dict[str, list[Advisory]] = {}
    size = 0
    try:
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
            for member in archive:
                size += member.size
                if size > MAX_UNPACKED:
                    raise ValueError("the list is too large")
                parts = PurePosixPath(member.name).parts
                if member.isfile() and parts[1:2] == ("crates",) and member.name.endswith(".md"):
                    content = archive.extractfile(member)
                    assert content is not None
                    if entry := _entry(content.read().decode("utf-8", "replace")):
                        found.setdefault(entry[0], []).append(entry[1])
    except (tarfile.TarError, OSError, EOFError, zlib.error) as error:
        raise ValueError(f"the list cannot be read: {error}") from error
    if not found:
        raise ValueError("the list is empty")
    return found


def _entry(text: str) -> tuple[str, Advisory] | None:
    head, _, rest = text.removeprefix("```toml").partition("\n```")
    try:
        data = tomllib.loads(head)
        about, versions = data["advisory"], data["versions"]
        kind = about.get("informational", "")
        if about.get("withdrawn") or kind not in ("", "unsound"):
            return None
        advisory = Advisory(
            about["id"], next((line[2:].strip() for line in rest.splitlines() if line.startswith("# ")), about["package"]),
            tuple(versions["patched"]), tuple(versions.get("unaffected", ())), kind == "unsound",
            tuple(data.get("affected", {}).get("os", ())), tuple(about.get("aliases", ())))
        advisory.affects("1.0.0")  # an entry with an unknown spelling must not stop a review later
        return about["package"], advisory
    except (KeyError, TypeError, ValueError, AttributeError):
        return None


# The packages --------------------------------------------------------------

_SOURCES = ("registry+https://github.com/rust-lang/crates.io-index", "sparse+https://index.crates.io/")


def packages(data: bytes) -> dict[tuple[str, str], int]:
    """Name and version of every package from crates.io, with the line of its version."""
    if len(data) > MAX_LOCK:
        return {}
    text = data.decode("utf-8", "replace")
    try:
        entries = tomllib.loads(text).get("package", [])
        chosen = {(entry["name"], entry["version"]) for entry in entries if entry.get("source") in _SOURCES}
    except (ValueError, KeyError, TypeError, AttributeError, RecursionError):
        return {}
    found: dict[tuple[str, str], int] = {}
    name = ""
    for number, line in enumerate(text.split("\n"), 1):
        key, _, value = line.strip().partition(" = ")
        if key == "[[package]]":
            name = ""
        elif key == "name":
            name = value.strip('"')
        elif key == "version" and (name, value.strip('"')) in chosen:
            found.setdefault((name, value.strip('"')), number)
    return found


def main(source: str, *paths: str) -> int:
    chosen = {path: found for path in paths if (found := packages(Path(path).read_bytes()))}
    if not chosen:
        return 0
    try:
        entries = read(Path(source).read_bytes())
    except (OSError, ValueError) as error:
        print(error, file=sys.stderr)
        return 2
    for path, wanted in chosen.items():
        for (name, version), line in wanted.items():
            for advisory in entries.get(name, ()):
                try:
                    affected = advisory.affects(version)
                except ValueError:  # a version that Cargo itself would not accept
                    continue
                if affected:
                    print(json.dumps({
                        "file": path, "line": line, "package": name, "version": version, "id": advisory.id,
                        "title": advisory.title, "fixed": advisory.patched, "systems": advisory.systems,
                        "aliases": advisory.aliases, "unsound": advisory.unsound}))
    return 0


if __name__ == "__main__":
    sys.exit(main(*sys.argv[1:]))
