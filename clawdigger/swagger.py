"""The page for trying out the API in the browser, made with Swagger UI.

Everybody in the network can open it without an access token, because it only shows what the source code shows, too. For
answers it needs one. It loads nothing from foreign servers: the files of Swagger UI are in the image, see ``Dockerfile``.

@relation(REV-097, scope=file)
"""

from __future__ import annotations

import os
from importlib.resources import files
from pathlib import Path

from starlette.responses import Response

#: Where the image has Swagger UI. Without these files there is no page.
FOLDER = Path(os.environ.get("CLAWDIGGER_SWAGGER_UI", "/opt/swagger-ui"))

_PAGE = """<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>API - ClawDigger</title><link rel="stylesheet" href="docs/swagger-ui.css">
<script src="docs/swagger-ui-bundle.js" defer></script><script src="docs/swagger.js" defer></script></head>
<body><div id="page"></div></body></html>
"""
_HEADERS = {
    "Content-Security-Policy": "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self' 'unsafe-inline'; "
                               "img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
    "X-Content-Type-Options": "nosniff",
    "Referrer-Policy": "no-referrer",
}


def answers(folder: Path, address: str) -> dict[str, Response]:
    """The page and its files by their paths, empty without Swagger UI."""
    try:
        style, script = ((folder / name).read_bytes() for name in ("swagger-ui.css", "swagger-ui-bundle.js"))
    except FileNotFoundError:
        return {}
    start = files("clawdigger").joinpath("swagger.js").read_bytes()
    return {address + path: Response(content, media_type=kind, headers=_HEADERS) for path, content, kind in (
        ("", _PAGE, "text/html"), ("/swagger-ui.css", style, "text/css"), ("/swagger-ui-bundle.js", script, "text/javascript"),
        ("/swagger.js", start, "text/javascript"))}
