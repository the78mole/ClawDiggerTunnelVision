"""The dialog of deploy/install.sh from the first question to the finished settings, with an invented Docker.

@relation(REV-902, scope=file)
"""

from __future__ import annotations

import shutil
import subprocess
from pathlib import Path
from typing import Any

import pytest
import yaml

DEPLOY = Path(__file__).parent.parent / "deploy"
EXAMPLE = (DEPLOY / "clawdigger.example.yml").read_text(encoding="utf-8")
HASH = "v1:aaaaaaaaaaaaaaaaaaaaaa==:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb="
#: Keeps the keys in a folder, and answers for the containers.
DOCKER = f"""#!/bin/bash
case "$*" in
    *"test -s"*) [ -s "$KEYS/${{!#}}" ] ;;
    *"cat > "*) cat > "$KEYS/${{!#}}" ;;
    *clawdigger-setup* | *tunnelvision-setup*) echo "$*" > "$KEYS/setup"; echo "4711 digger"; echo pem > "$KEYS/github-app.pem" ;;
    *-web:local" password") read -r one; [ ${{#one}} -ge 12 ] && echo '{HASH}' ;;
    *"/program check"*) echo "$*" >> "$KEYS/checked" ;;
    "compose stop service" | "compose up "*) echo "$2" >> "$KEYS/order" ;;
    *"port web"*) echo 127.0.0.1:8080 ;;
esac
"""


class Installer:
    def __init__(self, folder: Path) -> None:
        self.deploy, self.keys, self.programs = folder / "deploy", folder / "keys", folder / "bin"
        self.keys.mkdir()
        self.programs.mkdir()
        self.deploy.mkdir()
        shutil.copy(DEPLOY / "install.sh", self.deploy)
        (self.programs / "docker").write_text(DOCKER)
        (self.programs / "docker").chmod(0o755)

    def run(self, *answers: str, command: str = "install") -> subprocess.CompletedProcess[str]:
        return subprocess.run([self.deploy / "install.sh", command], input="\n".join([*answers, ""]), capture_output=True, text=True,
                              timeout=30, check=False, env={"PATH": f"{self.programs}:/usr/bin:/bin", "KEYS": str(self.keys)})

    @property
    def text(self) -> str:
        return (self.deploy / "clawdigger.yml").read_text()

    def settings(self) -> dict[str, Any]:
        found = yaml.safe_load(self.text)
        assert set(found) <= set(yaml.safe_load(EXAMPLE) | {"web": 0, "limits": 0, "publish": 0})  # the program knows these
        return found


@pytest.fixture
def installer(tmp_path: Path) -> Installer:
    return Installer(tmp_path)


FIRST = ("a/b  a/c", "y", "5 20.5 80", "month", "short", "a long password 1", "sk-secret", "", "new", "n")


def test_first_installation(installer: Installer) -> None:
    found = installer.run(*FIRST)
    assert found.returncode == 0, found.stderr
    settings = installer.settings()
    assert (settings["github"]["app_id"], settings["repositories"], settings["publish"]) == (4711, ["a/b", "a/c"], ["a/b", "a/c"])
    assert settings["limits"] == {"five_hours": 5, "week": 20.5, "month": 80, "hard": ["month"]}
    assert settings["web"]["sign_in"]["password"] == {"name": "admin", "hash": HASH}
    # internal/config/files_test.go reads this file as the programs do.
    assert installer.text == (DEPLOY.parent / "internal/config/testdata/installed.yml").read_text(encoding="utf-8")
    assert (installer.keys / "order").read_text().split() == ["stop", "up"]
    assert (installer.keys / "checked").read_text().splitlines() == [
        "compose exec -T service /program check -quiet", "compose exec -T service /program check -quiet",
        "compose exec -T service /program check"]
    assert (installer.deploy / "clawdigger.yml").stat().st_mode & 0o777 == 0o644
    assert (installer.keys / "anthropic-api-key").read_text() == "sk-secret\n"
    assert "sk-secret" not in found.stdout + found.stderr + installer.text
    asked = (installer.keys / "setup").read_text()
    assert asked.endswith("-owner a\n")
    again = installer.run()  # asks nothing any more
    assert (again.returncode, installer.settings()) == (0, settings)


def test_interrupted_installation_leaves_no_half(installer: Installer) -> None:
    assert installer.run(*FIRST[:4]).returncode == 1
    assert not (installer.deploy / "clawdigger.yml").exists()
    (installer.programs / "chmod").write_text("#!/bin/bash\nexit 1\n")  # a failure between writing and the end
    (installer.programs / "chmod").chmod(0o755)
    assert installer.run(*FIRST).returncode == 1
    assert (installer.deploy / "clawdigger.yml.new").exists()
    assert not (installer.deploy / "clawdigger.yml").exists()
    (installer.programs / "chmod").unlink()
    assert installer.run(*FIRST).returncode == 0


@pytest.mark.parametrize(("amounts", "hard", "expected"), [
    ("6 23 100", "none", ()), ("6 23 100", "all", ("five_hours", "week", "month")), ("0.5 1 2", "week month", ("week", "month"))])
def test_limits_change_nothing_else(installer: Installer, amounts: str, hard: str, expected: tuple[str, ...]) -> None:
    installer.run(*FIRST)
    path = installer.deploy / "clawdigger.yml"
    path.write_text(installer.text.replace("limits: {", "limits: {month_starts_on: 7, ").replace(
        "github: {", "github: {url: 'https://git.example.com', "))
    before = yaml.safe_load(installer.text)
    found = installer.run("0 1 2", ".5 1 2", "1 2", amounts, "day", hard, command="limits")
    assert found.returncode == 0, found.stderr
    assert found.stdout.count("does not fit") == 4
    limits = installer.settings()["limits"]
    assert ([limits["five_hours"], limits["week"], limits["month"]], limits["hard"], limits["month_starts_on"]) == (
        [float(amount) for amount in amounts.split()], list(expected), 7)
    after = yaml.safe_load(installer.text)
    assert {key: value for key, value in after.items() if key != "limits"} == {
        key: value for key, value in before.items() if key != "limits"}
    installer.run("", "new", "y", command="app")
    assert installer.settings()["github"]["url"] == "https://git.example.com"
    asked = (installer.keys / "setup").read_text()
    assert "-close" in asked
    assert "-public" not in asked


def test_app_for_several_accounts(installer: Installer) -> None:
    """@relation(REV-906, scope=function)"""
    found = installer.run("a/b B-1/c", *FIRST[1:-3], "an.org", "Org-1  123", "new", "c", "b-1", "n")
    assert found.returncode == 0, found.stderr
    assert installer.settings()["github"] == {
        "app_id": 4711, "private_key_file": "/run/secrets/github-app.pem", "accounts": ["Org-1", "123"]}
    asked = (installer.keys / "setup").read_text()
    assert "-owner b-1 -public" in asked
    installer.run("new", "a", "n", command="app")  # the accounts stay
    assert installer.settings()["github"]["accounts"] == ["Org-1", "123"]


def test_accounts_change_nothing_else(installer: Installer) -> None:
    """@relation(REV-906, scope=function)"""
    installer.run(*FIRST)
    path = installer.deploy / "clawdigger.yml"
    path.write_text(installer.text.replace("github: {", "github: {url: 'https://git.example.com', "))
    before = yaml.safe_load(installer.text)
    for answer, accounts in (("x y-z", ["x", "y-z"]), ("null", ["null"]), ("", None)):
        found = installer.run(answer, command="accounts")
        assert found.returncode == 0, found.stderr
        after = installer.settings()
        assert after["github"].pop("accounts", None) == accounts
        assert after == before
    assert (installer.keys / "order").read_text().split()[-2:] == ["stop", "up"]
