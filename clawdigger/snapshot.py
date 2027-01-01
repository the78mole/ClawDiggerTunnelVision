"""Read-only view of one commit and its change against a base commit.

Everything is read from the git objects, never from a working copy. A symbolic
link in a pull request can therefore not lead to files of this computer.
"""

from __future__ import annotations

import re
import subprocess
from dataclasses import dataclass, replace
from functools import cached_property
from pathlib import Path

MAX_LINES = 400
MAX_HITS = 100
_COMMIT = re.compile(r"[0-9a-f]{40}|[0-9a-f]{64}")
_HUNK = re.compile(r"^@@ -\d+(?:,(?P<old>\d+))? \+(?P<start>\d+)(?:,(?P<new>\d+))? @@")


def split_lines(data: bytes) -> list[str]:
    """Lines as git counts them. ``str.splitlines`` also splits at characters
    such as U+2028, which a pull request can put inside a line."""
    lines = data.decode("utf-8", "replace").split("\n")
    if not lines[-1]:
        lines.pop()
    return [line.removesuffix("\r") for line in lines]


#: The tree without any file, which git knows in every repository.
EMPTY = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"


class SnapshotError(Exception):
    """The repository or a commit cannot be read."""


@dataclass(frozen=True)
class Entry:
    """A file in the tree of the commit."""

    mode: str
    size: int

    @property
    def regular(self) -> bool:
        return self.mode in ("100644", "100755")


@dataclass(frozen=True)
class Snapshot:
    """The commit ``head`` and its change since ``base``."""

    repo: Path
    base: str
    head: str
    #: Patterns of files whose change is left out. They can still be read.
    ignore: tuple[str, ...] = ()
    #: Commit of an earlier review. Then only what is new since then counts as the change, without
    #: what came from the target branch.
    since: str = ""
    #: Only these files count as the change. Empty: all of them.
    only: tuple[str, ...] = ()

    @classmethod
    def open(cls, repo: Path, base: str, head: str, ignore: tuple[str, ...] = (), since: str = "") -> Snapshot:
        """Resolves the names to commits. ``base`` must be the merge base."""
        return cls(repo, _resolve(repo, base), _resolve(repo, head), ignore, _resolve(repo, since) if since else "")

    @classmethod
    def whole(cls, repo: Path, head: str, ignore: tuple[str, ...] = (), only: tuple[str, ...] = ()) -> Snapshot:
        """A commit without a change: every line of its files counts as new."""
        return cls(repo, EMPTY, _resolve(repo, head), ignore, only=only)

    @property
    def is_whole(self) -> bool:
        return self.base == EMPTY

    def _git(self, *args: str) -> bytes:
        return _git(self.repo, *args)

    @cached_property
    def tree(self) -> dict[str, Entry]:
        found = {}
        for line in self._git("ls-tree", "-r", "-l", "-z", self.head).split(b"\0"):
            if line:
                meta, name = line.split(b"\t", 1)
                mode, _kind, _sha, size = meta.split()
                found[name.decode("utf-8", "surrogateescape")] = Entry(
                    mode.decode(), int(size) if size != b"-" else 0
                )
        return found

    def content(self, path: str) -> bytes:
        entry = self.tree.get(path)
        if entry is None or not entry.regular:
            raise SnapshotError(f"no such file: {path}")
        return self._git("cat-file", "blob", f"{self.head}:{path}")

    def beginning(self, path: str, count: int) -> bytes:
        """The first bytes of a regular file, without reading a large one as a whole."""
        with subprocess.Popen(["git", "-C", str(self.repo), "cat-file", "blob", f"{self.head}:{path}"],
                              stdout=subprocess.PIPE, stderr=subprocess.DEVNULL) as process:
            assert process.stdout is not None
            data = process.stdout.read(count)
            process.kill()
        if len(data) < min(count, self.tree[path].size):
            raise SnapshotError(f"cannot read {path}")
        return data

    def contents(self, paths: list[str]) -> dict[str, bytes]:
        """Several regular files at once."""
        names = [path for path in paths if self.tree[path].regular and "\n" not in path]
        request = "".join(f"{self.head}:{path}\n" for path in names).encode("utf-8", "surrogateescape")
        raw = _git(self.repo, "cat-file", "--batch", given=request)
        found, at = {}, 0
        for path in names:
            end = raw.index(b"\n", at)
            size = int(raw[at:end].rsplit(b" ", 1)[1])
            found[path] = raw[end + 1:end + 1 + size]
            at = end + size + 2
        return found

    def base_content(self, path: str) -> bytes | None:
        """The file before the change, or ``None`` if there was no regular file."""
        return self._content_in(self.base, path)

    def start_content(self, path: str) -> bytes | None:
        """The same for the state with which ``head`` is compared, after a push the earlier review."""
        return self._content_in(self._start, path)

    def _content_in(self, state: str, path: str) -> bytes | None:
        found = self._git("ls-tree", "-z", state, "--", f":(literal){path}").split(b"\0")[0]
        if not found.startswith((b"100644 ", b"100755 ")):
            return None
        return self._git("cat-file", "blob", f"{state}:{path}")

    @cached_property
    def changed_files(self) -> list[str]:
        """Changed files that still exist, also with special characters in the name."""
        return [path for path in self.touched_files if path in self.tree]

    @cached_property
    def _start(self) -> str:
        """The state with which ``head`` is compared.

        For a push this is the earlier commit as it would be with the present target branch. So nothing
        that only came from there looks like a change. Where both sides had changed the same lines, it
        contains the marks of the conflict, and the change shows how it was solved.
        """
        if not self.since:
            return self.base
        try:
            made = _git(self.repo, "merge-tree", "--write-tree", "--no-messages", self.since, self.base, allowed=(0, 1))
        except SnapshotError:  # for example without a common commit
            return self.since
        return made.split(b"\n", 1)[0].decode()

    def reversed(self) -> Snapshot:
        """The same change backwards: what ``head`` no longer has counts as added. After a push, only what it removed."""
        return Snapshot(self.repo, self.head, self._start, self.ignore, only=self.only)

    @cached_property
    def _range(self) -> tuple[str, ...]:
        """Arguments for "git diff": both commits and the files that count."""
        chosen = [f":(literal){path}" for path in self.only] or ["."]
        return self._start, self.head, "--", *chosen, *(f":(exclude,glob){pattern}" for pattern in self.ignore)

    def line_counts(self) -> dict[str, int]:
        """Number of added lines of every changed file. Binary files are left out."""
        found = {}
        for line in self._git("diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv",
                              *self._range).split(b"\0"):
            added, _, rest = line.partition(b"\t")
            if added.isdigit():
                found[rest.partition(b"\t")[2].decode("utf-8", "surrogateescape")] = int(added)
        return found

    @cached_property
    def touched_files(self) -> list[str]:
        """Changed files, also deleted ones."""
        return self._names(*self._range)

    def touches(self, patterns: tuple[str, ...]) -> bool:
        """Whether the change contains a file that one of the patterns covers."""
        named = self._names(self._start, self.head, "--", *(f":(glob){pattern}" for pattern in patterns))
        return not set(self.touched_files).isdisjoint(named)

    def unread_files(self, before: list[str]) -> list[str]:
        """Files of the whole change that ``ignore`` leaves out. ``before``: those that the review of ``since`` left out.

        They still count, also if ``ignore`` does not name them any more, because only what is new since then is read.
        """
        read = set(replace(self, since="").touched_files) - (set(before) if self.since else set())
        return [path for path in self._names(self.base, self.head) if path not in read]

    @cached_property
    def moved_files(self) -> list[str]:
        """Every file that differs from the earlier review, also through the target branch."""
        return self._names(self.since or self.base, self.head)

    def _names(self, *which: str) -> list[str]:
        raw = self._git("diff", "--name-only", "-z", "--no-renames", *which)
        return [name.decode("utf-8", "surrogateescape") for name in raw.split(b"\0") if name]

    @cached_property
    def renamed_files(self) -> dict[str, str]:
        """New and earlier path of the files that were renamed, also if their content changed a little."""
        parts = self._git("diff", "--name-status", "-z", "--find-renames", "--diff-filter=R", "--no-ext-diff",
                          *self._range).split(b"\0")
        names = [part.decode("utf-8", "surrogateescape") for part in parts]
        return dict(zip(names[2::3], names[1::3], strict=False))

    @cached_property
    def changed_lines(self) -> dict[str, set[int]]:
        """Numbers of the added or changed lines of every file in ``head``."""
        if self.is_whole:
            return {path: set(range(1, len(split_lines(data)) + 1)) if b"\0" not in data[:8000] else set()
                    for path, data in self.contents(self.changed_files).items()}
        found = {path: self._lines_of(path, self.base) for path in self.changed_files}
        if self.since:
            found = {path: lines & self._lines_of(path, self._start) for path, lines in found.items()}
        return found

    def _lines_of(self, path: str, base: str) -> set[int]:
        diff = self._git(
            "diff", "--unified=0", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color",
            base, self.head, "--", f":(literal){path}",
        )
        lines: set[int] = set()
        for line in split_lines(diff):
            if match := _HUNK.match(line):
                start, count = int(match["start"]), int(match["new"] or 1)
                lines.update(range(start, start + count))
        return lines

    @cached_property
    def removed_lines(self) -> list[str]:
        """Text of the lines that the change removes or replaces."""
        raw = self._git(
            "diff", "--unified=0", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color",
            *self._range,
        )
        removed, left = [], 0
        for line in split_lines(raw):
            if left and line.startswith("-"):
                removed.append(line[1:])
                left -= 1
            elif match := _HUNK.match(line):
                left = int(match["old"] or 1)
        return removed

    def diff(self, context: int = 5) -> str:
        """The whole change as text, without the content of binary files."""
        raw = self._git(
            "-c", "core.quotePath=false", "diff", f"--unified={context}", "--find-renames",
            "--no-ext-diff", "--no-textconv", "--no-color", *self._range,
        )
        return raw.decode("utf-8", "replace")

    # Tools for the model -------------------------------------------------

    def read(self, path: str, start: int = 1, end: int | None = None) -> str:
        """Lines of a file with their numbers, at most ``MAX_LINES``."""
        data = self.content(path)
        if b"\0" in data[:8000]:
            return f"{path} is a binary file with {len(data)} bytes"
        lines = split_lines(data)
        start = max(1, start)
        last = min(len(lines), end if end is not None else len(lines), start + MAX_LINES - 1)
        text = "\n".join(f"{n}\t{lines[n - 1]}" for n in range(start, last + 1))
        return f"{path}, lines {start} to {last} of {len(lines)}\n{text}"

    def search(self, pattern: str, path: str = "") -> str:
        """Lines that match an extended regular expression."""
        spec = [f":(literal){path}"] if path else []
        result = subprocess.run(
            ["git", "-C", str(self.repo), "-c", "core.quotePath=false", "grep", "-n", "-I", "-E",
             "-e", pattern, self.head, "--", *spec],
            capture_output=True, check=False, timeout=60,
        )
        if result.returncode > 1:
            raise SnapshotError(result.stderr.decode("utf-8", "replace").strip())
        prefix = f"{self.head}:"
        hits = [line.removeprefix(prefix)[:300] for line in split_lines(result.stdout)]
        more = f"\n{len(hits) - MAX_HITS} more matches" if len(hits) > MAX_HITS else ""
        return "\n".join(hits[:MAX_HITS]) + more if hits else "no matches"

    def word(self, name: str) -> list[tuple[str, int, str]]:
        """Path, line number and text of every line that contains a whole word."""
        result = subprocess.run(
            ["git", "-C", str(self.repo), "grep", "-n", "-I", "-w", "-F", "-z", "-e", name, self.head],
            capture_output=True, check=False, timeout=60,
        )
        if result.returncode > 1:
            raise SnapshotError(result.stderr.decode("utf-8", "replace").strip())
        hits, prefix = [], f"{self.head}:".encode()
        for line in result.stdout.split(b"\n"):
            parts = line.split(b"\0", 2)
            # A file name with a line break gives incomplete lines. They are left out.
            if len(parts) == 3 and parts[0].startswith(prefix):
                path = parts[0].removeprefix(prefix).decode("utf-8", "surrogateescape")
                hits.append((path, int(parts[1]), parts[2].decode("utf-8", "replace")))
        return hits

    def list(self, prefix: str = "") -> str:
        """Names of the files below a directory."""
        prefix = prefix.strip("/")
        names = [n for n in self.tree if not prefix or n == prefix or n.startswith(prefix + "/")]
        more = f"\n{len(names) - 500} more files" if len(names) > 500 else ""
        return "\n".join(names[:500]) + more if names else "no files"


def _git(repo: Path, *args: str, given: bytes | None = None, allowed: tuple[int, ...] = (0,)) -> bytes:
    result = subprocess.run(
        ["git", "-C", str(repo), *args], capture_output=True, check=False, timeout=120, input=given or b""
    )
    if result.returncode not in allowed:
        raise SnapshotError(result.stderr.decode("utf-8", "replace").strip())
    return result.stdout


def _resolve(repo: Path, name: str) -> str:
    sha = _git(repo, "rev-parse", "--verify", "--end-of-options", f"{name}^{{commit}}")
    text = sha.decode().strip()
    if not _COMMIT.fullmatch(text):
        raise SnapshotError(f"not a commit: {name}")
    return text
