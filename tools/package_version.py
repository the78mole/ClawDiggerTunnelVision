"""Version of the package, read by hatchling while building (pyproject.toml).

@relation(DEL-002, scope=file)
"""

import os

__version__ = os.environ.get("CLAWDIGGER_VERSION") or "0.0.0"
