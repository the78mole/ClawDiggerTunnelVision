"""Known vulnerabilities in the packages that a repository uses, found with published lists.

For another language, three things are needed: a source in ``lists.SOURCES``, a program that compares a
file such as ``Cargo.lock`` with this list and prints a JSON object per ``Hit``, and an entry with
``list_name`` in ``analysers.ANALYSERS``.

@relation(REV-078, REV-079, scope=file)
"""

from __future__ import annotations

import json
from dataclasses import dataclass, field, replace

from clawdigger import analysers
from clawdigger.analysers import Analyser, Check, NotInstalledError, OutputError, Report
from clawdigger.lists import ListError, Lists
from clawdigger.snapshot import Snapshot

#: Texts of the findings: package, version, number of the entry and its title.
TEXTS = {
    "known": "`{0}` {1} has a known vulnerability: {2}, {3}",
    "unsound": "`{0}` {1} can break memory safety without unsafe code: {2}, {3}",
    "fixed": "Fixed in version {0}.",
    "not-fixed": "There is no fixed version yet.",
    "only-on": "It only affects these systems: {0}.",
    "other-names": "Other names: {0}.",
}


@dataclass(frozen=True)
class Hit:
    """A package with a known vulnerability."""

    path: str
    line: int
    id: str
    package: str
    version: str
    title: str
    fixed: tuple[str, ...] = ()
    systems: tuple[str, ...] = ()
    aliases: tuple[str, ...] = ()
    unsound: bool = False


@dataclass
class Result:
    """What one analyser found. Without ``complete``, nobody knows what is fixed."""

    report: Report
    hits: list[Hit] = field(default_factory=list)
    complete: bool = True
    #: The same for single files.
    unread: set[str] = field(default_factory=set)


def concerns(snapshot: Snapshot) -> bool:
    """Whether the change touches a file with packages, also one that is left out as generated."""
    return any(analyser.list_name and analyser.applies(path) and snapshot.tree[path].regular
               for path in replace(snapshot, ignore=()).changed_files for analyser in analysers.ANALYSERS)


class Vulnerabilities:
    def __init__(self, lists: Lists, check: Check) -> None:
        self._lists = lists
        self._check = check

    def find(self, snapshot: Snapshot) -> list[Result]:
        """What the change brings in, for a whole repository everything."""
        found = []
        for analyser in analysers.ANALYSERS:
            if analyser.list_name:
                # Files with packages are often left out of the change as generated, so ``ignore`` does not count here.
                result = self._compare(analyser, replace(snapshot, ignore=()), {
                    path for path, entry in snapshot.tree.items() if analyser.applies(path) and entry.regular})
                if result.report.files or not result.complete:
                    found.append(result)
        return found

    def _compare(self, analyser: Analyser, snapshot: Snapshot, paths: set[str]) -> Result:
        after, before = {}, {}
        for path in sorted(paths):
            content = snapshot.content(path)
            old = None if snapshot.is_whole else snapshot.base_content(snapshot.renamed_files.get(path, path))
            if content != old:
                after[path] = content
                if old is not None:
                    before[path] = old
        result = Result(Report(analyser.name, len(after)))
        if not after:
            return result
        large = {path for path, content in after.items() if len(content) > analysers.MAX_FILE}
        after = {path: content for path, content in after.items() if path not in large}
        before = {path: content for path, content in before.items() if path in after and len(content) <= analysers.MAX_FILE}
        try:
            if day := self._lists.refresh(analyser.list_name):
                result.report.state = f"ran with the list of {day}"
            # If the state before cannot be read, everything counts as new rather than getting lost.
            known = {(hit.path, hit.id, hit.package, hit.version) for hit in self._hits(analyser, before)[0]}
            hits, unread = self._hits(analyser, after)
            result.hits = [hit for hit in hits if (hit.path, hit.id, hit.package, hit.version) not in known]
            result.unread = unread | large
            if result.unread:
                result.report.state += f", could not read {', '.join(sorted(result.unread))}"
        except NotInstalledError:
            result.report.state, result.complete = "not installed", False
        except (ListError, OutputError) as error:
            result.report.state, result.complete = f"failed: {error}", False
        return result

    def _hits(self, analyser: Analyser, files: dict[str, bytes]) -> tuple[list[Hit], set[str]]:
        """The packages, and the files that the program cannot read."""
        if not files:
            return [], set()
        found, unread = [], set()
        for path, line, number, text in self._check(analyser, files):
            if not number:
                unread.add(path)
                continue
            data = json.loads(text)
            found.append(Hit(path, line, number, data["package"], data["version"], data["title"], tuple(data["fixed"]),
                             tuple(data["systems"]), tuple(data["aliases"]), data["unsound"]))
        return sorted(found, key=lambda hit: (hit.unsound, hit.path, hit.line, hit.id)), unread
