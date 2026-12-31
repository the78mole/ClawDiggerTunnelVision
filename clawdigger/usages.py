"""Where the names that a change defines, alters or removes are used elsewhere.

This is a text search over many languages, not a compiler. It gives the model
places to look at and never leads to a finding by itself.
"""

from __future__ import annotations

import re
from dataclasses import dataclass

from clawdigger.snapshot import Snapshot, split_lines

MAX_NAMES = 40
MAX_PLACES = 8
MANY = 40  # a name with more places is too common to say anything
_DEFINITION = re.compile(
    r"^(?P<indent>[ \t]*)(?:(?:export|default|pub(?:\([\w:\s]+\))?|public|private|protected|internal|static|"
    r"final|abstract|async|unsafe|inline|constexpr|extern|virtual|override|readonly|declare)\s+)*"
    r"(?:def|fn|func|fun|function|class|struct|enum|union|trait|interface|type|const|static|let|var|val|"
    r"namespace|module|macro_rules!|#\s*define|(?i:CREATE\s+(?:OR\s+REPLACE\s+)?(?:TABLE|VIEW|FUNCTION)))\s+"
    r"(?:mut\s+|\([^)]*\)\s*|(?i:IF\s+NOT\s+EXISTS)\s+)?(?P<name>[A-Za-z_]\w{3,})"
)
# Type parameters such as "<K, List<V>>". The limited nesting leaves only one way to read a text. With "<.*>"
# there would be so many for a crafted line that the search never ends.
_PARAMETERS = r"<(?:[^()<>]|<(?:[^()<>]|<[^()<>]*>)*>)*>"
# A function in C style, or a constant in capitals, both only at the left margin.
_MARGIN = re.compile(
    r"(?!(?:return|else|if|for|while|switch|case|throw|new|delete|using|import|from|print)\b)"
    rf"(?:(?:[\w:]+(?:{_PARAMETERS})?[\s*&]+)+(?:\w+::)*(?P<function>[A-Za-z_]\w{{3,}})\s*\([^;=]*$"
    r"|(?P<constant>[A-Z][A-Z0-9_]{3,})\s*(?::[^=]+)?=(?!=))"
)
_EVERYWHERE = {"main", "__init__"}
_LOCAL = re.compile(r"^[ \t]+(?:let|var|val|const)\b")


@dataclass(frozen=True)
class Usage:
    name: str
    removed: bool  # no longer defined on a changed line
    places: list[str]
    total: int


def _defined(line: str) -> str:
    """The name that a line defines, but not a local variable."""
    if match := _DEFINITION.match(line):
        return "" if _LOCAL.match(line) else match["name"]
    if match := _MARGIN.match(line[:300]):
        return match["function"] or match["constant"]
    return ""


def _around(lines: list[str], number: int) -> str:
    """The function or type that contains a line, judged by the indentation."""
    text = lines[number - 1]
    depth = len(text) - len(text.lstrip()) if text.strip() else len(text) + 1
    for line in reversed(lines[: number - 1]):
        if line.strip() in ("", "{"):
            continue
        indent = len(line) - len(line.lstrip())
        if indent < depth:
            if name := _defined(line):
                return name
            depth = indent
        if depth == 0:
            break
    return ""


def _names(snapshot: Snapshot) -> dict[str, bool]:
    """Touched names in the order of the change, and whether each was removed."""
    names: dict[str, bool] = {}
    for path, numbers in snapshot.changed_lines.items():
        if not snapshot.tree[path].regular:
            continue
        data = snapshot.content(path)
        if b"\0" in data[:8000]:
            continue
        lines = split_lines(data)
        for number in sorted(numbers):
            if name := _defined(lines[number - 1]) or _around(lines, number):
                names[name] = False
    for line in snapshot.removed_lines:
        if name := _defined(line):
            names.setdefault(name, True)
    return names


def find(snapshot: Snapshot) -> list[Usage]:
    """Places outside the changed lines. Removed names come first."""
    names = {name: gone for name, gone in _names(snapshot).items() if name not in _EVERYWHERE}
    found = []
    for name in sorted(names, key=lambda name: not names[name])[:MAX_NAMES]:
        places = [
            f"{path}:{number}: {text.strip()[:120]}" for path, number, text in snapshot.word(name)
            if number not in snapshot.changed_lines.get(path, ()) and _defined(text) != name
        ]
        if places and len(places) <= MANY:
            found.append(Usage(name, names[name], places[:MAX_PLACES], len(places)))
    return found


def text(usages: list[Usage]) -> list[str]:
    lines = []
    for usage in usages:
        state = "removed or renamed" if usage.removed else "changed"
        more = f", first {len(usage.places)} shown" if usage.total > len(usage.places) else ""
        lines += [f"{usage.name} ({state}, {usage.total} places{more})", *(f"  {p}" for p in usage.places)]
    return lines
