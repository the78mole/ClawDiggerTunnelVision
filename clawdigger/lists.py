"""Published lists that analysers compare with, for example of known vulnerabilities.

The container of the analysers has no network. So the service fetches the lists and puts them into a
folder that both see, with a folder of its own for every tool: ``<lists>/<tool>/list``. A list is only
asked for when a review needs it, and only sent if it has changed since the last time (``ETag``). The
request says nothing about the repository.

@relation(REV-079, scope=file)
"""

from __future__ import annotations

import http.client
import urllib.error
import urllib.request
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path

from clawdigger import rustsec

TIMEOUT = 30


class ListError(Exception):
    """There is no list to compare with."""


@dataclass(frozen=True)
class Source:
    address: str
    limit: int
    #: Raises ``ValueError`` if this is no such list. Then the last good one stays.
    check: Callable[[bytes], object]


#: By the name of the folder, which an analyser names in ``Analyser.list_name``.
SOURCES = {
    # 0.7 MB at the end of 2026
    "rustsec": Source("https://codeload.github.com/rustsec/advisory-db/tar.gz/refs/heads/main", 20_000_000, rustsec.read),
}

#: Gives the list, or ``None`` if it is still the one with this mark, and the mark of the list.
Fetch = Callable[[Source, str], tuple[bytes | None, str]]


def download(source: Source, mark: str) -> tuple[bytes | None, str]:
    request = urllib.request.Request(source.address, headers={"If-None-Match": mark} if mark else {})  # noqa: S310
    try:
        with urllib.request.urlopen(request, timeout=TIMEOUT) as answer:  # noqa: S310 (addresses of this file)
            data = answer.read(source.limit + 1)
            if len(data) > source.limit:
                raise ListError("the list is too large")
            return data, answer.headers.get("ETag", "")
    except urllib.error.HTTPError as error:
        if error.code == 304:
            return None, mark
        raise ListError(f"no list, the server answers {error.code}") from error
    except (OSError, ValueError, http.client.HTTPException) as error:  # the last one if the answer breaks off
        raise ListError(f"no list: {error}") from error


class Lists:
    def __init__(self, folder: Path, fetch: Fetch = download, sources: Mapping[str, Source] | None = None) -> None:
        self._folder = folder
        self._fetch = fetch
        self._sources = SOURCES if sources is None else sources

    def refresh(self, name: str) -> str:
        """Fetches the list if there is a newer one.

        Gives the day of the last copy if that did not work, otherwise an empty text. Raises ``ListError``
        if there is no list at all.
        """
        source, folder = self._sources[name], self._folder / name
        target, mark_file = folder / "list", folder / "etag"
        try:
            mark = mark_file.read_text(encoding="utf-8") if target.is_file() else ""
        except (OSError, ValueError):
            mark = ""
        try:
            data, mark = self._fetch(source, mark)
            if data is not None:
                source.check(data)
                folder.mkdir(parents=True, exist_ok=True)
                mark_file.unlink(missing_ok=True)  # a mark must never belong to another list
                new = folder / "new"
                new.write_bytes(data)
                new.replace(target)  # an analyser that reads the old one goes on with it
                mark_file.write_text(mark, encoding="utf-8")
            return ""
        except (ListError, OSError, ValueError) as error:
            try:
                return datetime.fromtimestamp(target.stat().st_mtime, UTC).strftime("%Y-%m-%d")
            except OSError:
                hint = ", see the volume lists in compose.yml" if isinstance(error, OSError) else ""
                raise ListError(f"{error}{hint}") from error
