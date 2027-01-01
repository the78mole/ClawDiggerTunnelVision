"""What the log needs in several parts of the program. Without other imports, because the receiver of the webhooks uses it."""

from __future__ import annotations


def in_one_line(text: str) -> str:
    """For the log, so that no text from outside can look like a line of its own."""
    return text.replace("\r", " ").replace("\n", " ")
