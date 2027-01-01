"""Checks the licenses of all components that ClawDiggerTunnelVision uses.

Usage: ``python tools/check_licenses.py``

Looks at all Python packages that are installed next to this program.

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

# ClawDiggerTunnelVision itself.
OWN = {"clawdigger"}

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


# ClawDiggerTunnelVision also runs on these. A package that is only used there counts too.
PLATFORMS = (
    {},
    {"sys_platform": "win32", "platform_system": "Windows", "os_name": "nt"},
    {"sys_platform": "darwin", "platform_system": "Darwin", "os_name": "posix"},
)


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


def part_of_the_service() -> set[str]:
    """Packages that are installed with the service, not only for tests.

    Includes the ones for other operating systems, even if they are missing here.
    """
    # One platform after the other, because a package may be needed on only one of them,
    # and then its own requirements for the others do not count.
    return set().union(*map(_part_of_the_service_on, PLATFORMS))


def _part_of_the_service_on(platform: dict[str, str]) -> set[str]:
    from packaging.requirements import Requirement

    # Name and extra of each package, "" for the package itself.
    found: set[tuple[str, str]] = set()
    waiting = [("clawdigger", "")]
    while waiting:
        name, extra = waiting.pop()
        if (name, extra) in found:
            continue
        found.add((name, extra))
        try:
            requirements = metadata.requires(name) or []
        except metadata.PackageNotFoundError:
            continue
        for requirement in map(Requirement, requirements):
            marker = requirement.marker
            if marker is None or marker.evaluate({**platform, "extra": extra}):
                name_of_requirement = normalized(requirement.name)
                waiting += [(name_of_requirement, wanted) for wanted in ("", *requirement.extras)]
    return {name for name, _ in found}


def python() -> Iterator[Component]:
    shipped = part_of_the_service()
    installed = {normalized(distribution.metadata["Name"]) for distribution in metadata.distributions()}
    # Checked by hand, a package for another system can go into EXCEPTIONS.
    for name in shipped - installed - OWN:
        yield Component(name, "(not installed here)", EXCEPTIONS.get(name))
    for distribution in metadata.distributions():
        name = normalized(distribution.metadata["Name"])
        if name not in OWN:
            license = python_license(distribution.metadata)
            yield Component(name, distribution.version, license, name not in shipped)


SOURCES = {"python": python}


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
