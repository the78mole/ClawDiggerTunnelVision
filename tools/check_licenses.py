"""Checks the licenses of all components that ClawDiggerTunnelVision uses.

Usage: ``python tools/check_licenses.py``

Looks at all Python packages that are installed next to this program, and at the Go modules in go.mod.

Ends with exit code 1 if a license is missing, unknown or not allowed. To allow
one, add it below and give the reason in the pull request.

@relation(DEL-003, scope=file)
"""

from __future__ import annotations

import re
import sys
from collections.abc import Iterator
from dataclasses import dataclass
from importlib import metadata
from pathlib import Path

# Open source licenses without conditions for the code of ClawDiggerTunnelVision itself, by
# their SPDX identifiers.
ALLOWED = {
    "0BSD",
    "Apache-2.0",
    "BSD-2-Clause",
    "BSD-3-Clause",
    "BSL-1.0",
    "CC0-1.0",
    "ISC",
    "MIT",
    "MIT-0",
    "PSF-2.0",
    "Unicode-3.0",
    "Unlicense",
    "Zlib",
}
# Additionally for tools that build or test ClawDiggerTunnelVision and are not part of it.
ALLOWED_FOR_TOOLS = {
    # Asks for a mention in advertising, only in old parts of xlrd.
    "LicenseRef-BSD-advertising",
    "MPL-2.0",
}

# Packages whose metadata does not state the license clearly, checked by hand.
EXCEPTIONS = {
    # Public domain, some files BSD-2-Clause, see its COPYING.rst. Only a file
    # for Emacs is under the GPL, and the package does not contain it.
    "docutils": "BSD-2-Clause",
    # States no version. The file LICENSE has it.
    "trove-classifiers": "Apache-2.0",
    # These only say "BSD".
    "jinja2": "BSD-3-Clause",
    "ply": "BSD-3-Clause",
    "pyserial": "BSD-3-Clause",
    "pysocks": "BSD-3-Clause",
    "semantic-version": "BSD-2-Clause",
    "webencodings": "BSD-3-Clause",
    "xlrd": "BSD-3-Clause AND LicenseRef-BSD-advertising",
}

# Python packages often have a name instead of an SPDX identifier. Names that
# fit several licenses, such as "BSD", are missing here on purpose.
NAMES = {
    "apache 2.0": "Apache-2.0",
    "apache license 2.0": "Apache-2.0",
    "mit license": "MIT",
    "mozilla public license 2.0 (mpl 2.0)": "MPL-2.0",
    "psfl": "PSF-2.0",
    "the unlicense (unlicense)": "Unlicense",
}


@dataclass(frozen=True)
class Component:
    name: str
    version: str
    license: str | None
    #: Only builds or tests ClawDiggerTunnelVision.
    tool: bool = False

    @property
    def allowed(self) -> bool:
        licenses = ALLOWED | ALLOWED_FOR_TOOLS if self.tool else ALLOWED
        return self.license is not None and fits(self.license, licenses)


def fits(expression: str, allowed: set[str]) -> bool:
    """Whether an SPDX expression can be fulfilled with the allowed licenses."""
    tokens = re.findall(r"[()]|[^\s()]+", expression.replace("/", " OR "))
    position = 0

    def peek() -> str:
        return tokens[position] if position < len(tokens) else ""

    def take() -> str:
        nonlocal position
        position += 1
        if position > len(tokens):
            raise ValueError("the expression ends too early")
        return tokens[position - 1]

    def either() -> bool:
        result = both()
        while peek() == "OR":
            take()
            # Not "result or both()", which would not read the rest.
            result = both() or result
        return result

    def both() -> bool:
        result = single()
        while peek() == "AND":
            take()
            result = single() and result
        return result

    def single() -> bool:
        name = take()
        if name == "(":
            result = either()
            if take() != ")":
                raise ValueError("a parenthesis is not closed")
            return result
        if name in (")", "AND", "OR", "WITH"):
            raise ValueError(f"unexpected {name}")
        if peek() == "WITH":
            name = f"{name} {take()} {take()}"
        return name in allowed

    try:
        result = either()
    except ValueError:
        return False
    # Something left over means that this is not a valid expression.
    return result and position == len(tokens)


def normalized(name: str) -> str:
    return re.sub(r"[-_.]+", "-", name).lower()


def python_license(package: metadata.PackageMetadata) -> str | None:
    if (name := normalized(package["Name"])) in EXCEPTIONS:
        return EXCEPTIONS[name]
    if expression := package.get("License-Expression"):
        return expression
    # Some packages put the whole text here. Its first line is the name.
    if stated := (package.get("License") or "").strip():
        first = stated.splitlines()[0].strip()
        return NAMES.get(first.lower(), first)
    # Several licenses may be a choice or apply to different parts, so all of
    # them must be allowed.
    names = [
        classifier.rpartition(" :: ")[2]
        for classifier in package.get_all("Classifier") or []
        if classifier.startswith("License :: ") and classifier != "License :: OSI Approved"
    ]
    return " AND ".join(NAMES.get(name.lower(), name) for name in names) or None


def python() -> Iterator[Component]:
    """All installed packages. They only build and test, and none of them is part of ClawDiggerTunnelVision."""
    for distribution in metadata.distributions():
        yield Component(normalized(distribution.metadata["Name"]), distribution.version, python_license(distribution.metadata), tool=True)


#: Go modules name no license, so every one is checked by hand.
GO = {
    "github.com/dustin/go-humanize": "MIT",
    "github.com/google/uuid": "BSD-3-Clause",
    "github.com/mattn/go-isatty": "MIT",
    "github.com/ncruces/go-strftime": "MIT",
    "github.com/remyoudompheng/bigfft": "BSD-3-Clause",
    "go.yaml.in/yaml/v3": "MIT AND Apache-2.0",
    "golang.org/x/crypto": "BSD-3-Clause",
    "golang.org/x/sys": "BSD-3-Clause",
    "modernc.org/libc": "BSD-3-Clause AND MIT",  # with parts of musl
    "modernc.org/mathutil": "BSD-3-Clause",
    "modernc.org/memory": "BSD-3-Clause",
    "modernc.org/sqlite": "BSD-3-Clause",  # SQLite itself is in the public domain
}
GO_MOD = Path(__file__).resolve().parent.parent / "go.mod"


def go(path: Path = GO_MOD) -> Iterator[Component]:
    """All modules whose code is used, also indirectly. go.sum names many more, which only the authors of others use."""
    for name, version in re.findall(r"^(?:require\s+|\t)(\S+\.\S+)\s+(v\S+)", path.read_text(encoding="utf-8"), re.MULTILINE):
        yield Component(name, version, GO.get(name))


SOURCES = {"python": python, "go": go}


def main(names: list[str]) -> int:
    if unknown := set(names) - set(SOURCES):
        print(f"unknown: {', '.join(sorted(unknown))}. Possible: {', '.join(SOURCES)}", file=sys.stderr)
        return 2
    failed = False
    for name in names or SOURCES:
        components = sorted(set(SOURCES[name]()), key=lambda component: (component.name, component.version))
        refused = [component for component in components if not component.allowed]
        print(f"{name}: {len(components)} components, {len(refused)} not allowed")
        for component in refused:
            use = "only a tool" if component.tool else "part of ClawDiggerTunnelVision"
            print(f"  {component.name} {component.version} ({use}): {component.license or 'no license stated'}")
        # Nothing found means that the check itself does not work.
        failed |= bool(refused) or not components
    return int(failed)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
