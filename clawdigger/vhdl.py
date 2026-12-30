"""Checks whether VHDL files can be read at all, with the parser of GHDL.

Runs as a program of its own: ``python -I vhdl.py FILE...`` prints one JSON object per file with an
error. "ghdl -f" only reads the files and lists their design units. It neither compiles nor runs
them, so that missing packages and libraries are no errors.

@relation(REV-062, scope=file)
"""

from __future__ import annotations

import json
import re
import subprocess
import sys

#: The words of the language differ. A file is only broken if no version of the standard can read it.
STANDARDS = ("08", "93", "19")
_ERROR = re.compile(r"^(?P<file>\./.+?):(?P<line>\d+):\d+:error: (?P<text>.*)$", re.MULTILINE)


def check(path: str) -> tuple[int, str] | None:
    """Line and text of the first error, or ``None``."""
    first = None
    for standard in STANDARDS:
        # "--" would be read as a file, but every name begins with "./".
        result = subprocess.run(["ghdl", "-f", f"--std={standard}", "-frelaxed", path], capture_output=True, text=True,
                                errors="surrogateescape", check=False, timeout=60)
        error = _ERROR.search(result.stderr + "\n" + result.stdout)
        if error is None:
            if result.returncode:
                raise RuntimeError(f"ghdl, exit code {result.returncode}: {result.stderr.strip()[:200]}")
            return None
        first = first or (int(error["line"]), error["text"])
    return first


def main(paths: list[str]) -> None:
    for path in paths:
        if error := check(path):
            print(json.dumps({"file": path, "line": error[0], "text": error[1]}))


if __name__ == "__main__":
    main(sys.argv[1:])
