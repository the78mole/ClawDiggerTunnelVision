"""Checks whether JSON, YAML and XML files can be read at all.

Runs as a program of its own, so that a hostile file can only end this process:
``python -I syntax.py FILE...`` prints one JSON object per file with an error.
Nothing is expanded or loaded: YAML aliases stay unresolved, and no external
entity of an XML file is opened.
"""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path, PurePosixPath
from xml.parsers import expat

import yaml

JSON_FILES = (".json", ".jsonc")
YAML_FILES = (".yml", ".yaml")
XML_FILES = (".xml", ".svg", ".xsd", ".xsl", ".xslt")

# Marks of templates (Jinja, Go, Handlebars). The file is only valid after they are filled in.
_TEMPLATE = re.compile(rb"\{%|(?<!\$)\{\{")
_STRING_OR_COMMENT = re.compile(r'"(?:[^"\\\n]|\\.)*"|//[^\n]*|/\*.*?\*/', re.DOTALL)
_STRING_OR_COMMA = re.compile(r'"(?:[^"\\\n]|\\.)*"|,(?=\s*[}\]])')
# These programs accept a comma after the last element.
_LENIENT = re.compile(r"(?:^|/)(?:\.vscode/[^/]+|[tj]sconfig[^/]*|\.?devcontainer|\.eslintrc|\.swcrc)\.json$|\.jsonc$")


def template(data: bytes) -> bool:
    return _TEMPLATE.search(data) is not None


def _blank(text: str) -> str:
    """Spaces of the same length, so that every line number stays."""
    return re.sub(r"[^\n]", " ", text)


def _check_json(path: str, data: bytes) -> tuple[int, str] | None:
    try:
        json.loads(data)
        return None
    except json.JSONDecodeError as error:
        first = error.lineno, error.msg
    except UnicodeDecodeError as error:
        return data.count(b"\n", 0, error.start) + 1, "not a valid text encoding"
    text = data.decode("utf-8-sig", "replace")
    plain = _STRING_OR_COMMENT.sub(lambda m: m[0] if m[0].startswith('"') else _blank(m[0]), text)
    # A file with comments is meant for a program that allows them, and mostly
    # such a program also allows a comma after the last element.
    if plain != text or _LENIENT.search(path):
        plain = _STRING_OR_COMMA.sub(lambda m: m[0] if m[0].startswith('"') else " ", plain)
        try:
            json.loads(plain)
            return None
        except json.JSONDecodeError as error:
            return error.lineno, error.msg
    return first


def _check_yaml(_path: str, data: bytes) -> tuple[int, str] | None:
    try:
        for _event in yaml.parse(data, Loader=getattr(yaml, "CSafeLoader", yaml.SafeLoader)):
            pass
    except yaml.MarkedYAMLError as error:
        mark = error.problem_mark or error.context_mark
        return (mark.line + 1 if mark else 1), error.problem or "invalid YAML"
    except yaml.YAMLError as error:
        return 1, str(error).split("\n")[0]
    return None


def _check_xml(_path: str, data: bytes) -> tuple[int, str] | None:
    try:
        expat.ParserCreate(namespace_separator=" ").Parse(data, True)
    except expat.ExpatError as error:
        return error.lineno, expat.ErrorString(error.code)
    except (LookupError, ValueError):
        return None  # An encoding that this parser does not know.
    return None


CHECKS = {
    **dict.fromkeys(JSON_FILES, _check_json),
    **dict.fromkeys(YAML_FILES, _check_yaml),
    **dict.fromkeys(XML_FILES, _check_xml),
}


def check(path: str, data: bytes) -> tuple[int, str] | None:
    """Line and text of the first error, or ``None``."""
    try:
        error = CHECKS[PurePosixPath(path).suffix.lower()](path, data)
    except RecursionError:
        return 1, "nested too deeply"
    return None if error and template(data) else error


def main(paths: list[str]) -> None:
    for path in paths:
        if error := check(path, Path(path).read_bytes()):
            print(json.dumps({"file": path, "line": error[0], "text": error[1]}))


if __name__ == "__main__":
    main(sys.argv[1:])
