"""Commands in comments, such as ``@clawdigger review deep``.

Everybody can write a comment. So a command is one line with fixed words, and the
service asks GitHub for the role of its author before it does anything.

@relation(REV-009, scope=file)
"""

from __future__ import annotations

import re
from dataclasses import dataclass

NAMES = ("review", "guide", "resolve", "help")


@dataclass(frozen=True)
class Command:
    name: str  # one of NAMES. "help" also stands for everything that is not a command
    deep: bool = False
    force: bool = False

    def __str__(self) -> str:
        return " ".join([self.name, *(["deep"] if self.deep else []), *(["force"] if self.force else [])])


def parse(text: str, bot: str) -> Command | None:
    """The first command of a comment. ``None`` if no line begins with the name of the bot.

    Quoted lines and blocks of code are left out, so an answer does not repeat the command.
    """
    mention = re.compile(rf" {{0,3}}@{re.escape(bot)}(?:\[bot\])?(?![\w-])[ \t,:]*(.*)", re.IGNORECASE)
    fence = ""
    for line in re.split(r"\r\n?|\n", text):
        # Only a line without further text closes a block, and one with "`" behind the marks opens none.
        if mark := re.match(r" {0,3}(?:(`{3,})([^`]*)|(~{3,})(.*))$", line):
            marks, more_text = mark[1] or mark[3], mark[2] or mark[4]
            if not fence:
                fence = marks
            elif marks.startswith(fence) and not (more_text or "").strip(" \t"):
                fence = ""
        elif not fence and (match := mention.match(line)):
            name, *more = match[1].lower().rstrip(" .!").split() or ["help"]
            if name not in NAMES or (more and name != "review") or not set(more) <= {"deep", "force"}:
                return Command("help")
            return Command(name, "deep" in more, "force" in more)
    return None
