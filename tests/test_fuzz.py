"""The fuzzer itself needs Atheris and runs in its own workflow."""

import ast
from pathlib import Path

import yaml

ROOT = Path(__file__).parent.parent


def test_workflow_runs_every_target() -> None:
    """@relation(DEL-007, scope=function)"""
    script = ast.parse((ROOT / "fuzz/clawdigger_fuzz.py").read_text(encoding="utf-8"))
    (targets,) = [[key.value for key in node.value.keys] for node in script.body
                  if isinstance(node, ast.Assign) and node.targets[0].id == "TARGETS"]
    workflow = yaml.safe_load((ROOT / ".github/workflows/fuzz.yml").read_text(encoding="utf-8"))
    assert workflow["jobs"]["fuzz"]["strategy"]["matrix"]["target"] == targets
    assert {path.name for path in (ROOT / "fuzz/corpus").iterdir()} == set(targets)
