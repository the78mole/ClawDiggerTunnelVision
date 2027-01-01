"""Settings of the installation and of a reviewed repository.

The file of the installation is trusted. The file ``.clawdigger.yml`` of a
repository, or ``.clawdigger/config.yml``, comes from its target branch. It can
change how a review works, but it cannot extend limits, people or the list of
allowed models.

Every error names the line, because a typing error must not silently switch off
a restriction. Names that this version does not know are left out and reported, so
that both files can be newer than the service.
"""

from __future__ import annotations

import logging
import re
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field, fields, replace
from pathlib import Path
from typing import Any, NamedTuple
from urllib.parse import urlsplit

import yaml

from clawdigger.analysers import LISTS
from clawdigger.provider import EFFORTS, PRICES, SMALL_PRICES

log = logging.getLogger("clawdigger")

#: Address of the public GitHub.
GITHUB = "https://github.com"
REPO_FILE = ".clawdigger.yml"
#: Folder in a repository for its settings and rules.
REPO_FOLDER = ".clawdigger"
#: Where the settings of a repository can stand. The first one that exists counts.
REPO_FILES = (REPO_FILE, f"{REPO_FOLDER}/config.yml")
#: Characters of all rules of a repository together. Every review that they fit pays for them.
MAX_OWN_RULES = 20_000
_MAX_FILE = 100_000
_MAX_UNKNOWN = 50
_DOCS = "https://github.com/the78mole/ClawDiggerTunnelVision/blob/main/docs"
#: Also bots such as "renovate[bot]", and names that a company manages, which contain "_".
_LOGIN = re.compile(r"[A-Za-z0-9][A-Za-z0-9_-]{0,99}(\[bot\])?")
#: With the longest names, because the receiver of the webhooks also checks text of strangers with it.
REPOSITORY = re.compile(r"[A-Za-z0-9-]{1,100}/[A-Za-z0-9._-]{1,100}")

#: Clean code principles by their usual abbreviation, with the rule in clean-code.md. docs/clean-code.md explains them.
PRINCIPLES = {
    "DRY": "CC-RED-01", "KISS": "CC-RED-02", "BOO": "CC-RED-03", "FCOI": "CC-RED-04",
    "IOSP": "CC-RED-05", "RCA": "CC-RED-06", "SLA": "CC-ORA-01", "SRP": "CC-ORA-02",
    "SOC": "CC-ORA-03", "SCC": "CC-ORA-04", "ISP": "CC-YEL-01", "DIP": "CC-YEL-02",
    "LSP": "CC-YEL-03", "POLA": "CC-YEL-04", "IHP": "CC-YEL-05", "OCP": "CC-GRN-01",
    "TDA": "CC-GRN-02", "LOD": "CC-GRN-03", "IRD": "CC-BLU-01", "YAGNI": "CC-BLU-02",
    "COMP": "CC-BLU-03",
}
_PRINCIPLE_OF = {rule: name for name, rule in PRINCIPLES.items()}


def principle(kind: str, rule: str) -> str:
    """The abbreviation of the principle behind a clean code remark, empty for everything else.

    The model writes ``rule`` and sometimes adds the name of the rule to its ID.

    @relation(REV-101, scope=function)
    """
    return _PRINCIPLE_OF.get(rule.strip()[:len("CC-RED-01")], "") if kind == "clean_code" else ""


def principle_page(name: str, german: bool) -> str:
    """Where the documentation explains a principle."""
    return f"{_DOCS}/clean-code{'_de' if german else ''}.md#{name.lower()}"


#: Files in which people keep requirements: StrictDoc, ReqIF, Doorstop, Sphinx-Needs and plain documents.
_DOCUMENTS = (".sdoc", ".reqif", ".md", ".markdown", ".rst", ".adoc", ".asciidoc", ".txt", ".tex", ".yml", ".yaml")

#: Additional rules for written requirements. They share rules/requirements.md.
FOR_REQUIREMENTS = ("ears", "sophist", "incose", "iso29148")

#: Additional rules for special fields, as files in rules/packs. Each has to be switched on. The value names the
#: files without which it does not matter, empty: it goes with every change.
PACKS: dict[str, tuple[str, ...]] = {
    "kicad": (".kicad_sch", ".kicad_pcb", ".kicad_sym", ".kicad_mod", ".kicad_pro", ".kicad_dru"),
    "vhdl": (".vhd", ".vhdl", ".xdc", ".sdc", ".lpf", ".pcf", ".ucf"),
    "embedded": (),
    "freertos": (),
    "arduino": (),
    "automotive": (),
    **dict.fromkeys(FOR_REQUIREMENTS, _DOCUMENTS),
    "openssf": (".yml", ".yaml", ".json", ".json5", ".toml", ".md", ".txt", ""),  # "" stands for LICENSE and Dockerfile
}
GROUPS = ("maintainers", "collaborators", "outside")

#: Files that programs write. They are not reviewed, and a pull request with only such files is skipped.
GENERATED = (
    "**/*.lock", "**/package-lock.json", "**/npm-shrinkwrap.json", "**/pnpm-lock.yaml", "**/go.sum",
    "**/gradle.lockfile", "**/.terraform.lock.hcl", "**/packages.lock.json", "**/Package.resolved",
    "**/*.min.js", "**/*.min.css", "**/*.map",
)

#: A pull request that only changes these and generated files is skipped.
DATA = ("**/*.csv", "**/*.tsv", "**/*.parquet", "**/*.ndjson", "**/*.geojson")


#: Files whose change only a person may approve: what a merge cannot take back, and what decides about checks and reviews.
NOT_APPROVED = (".github/**", "CODEOWNERS", "docs/CODEOWNERS", REPO_FILE, f"{REPO_FOLDER}/**",
                "**/migrations/**", "**/*.sql", "**/*.tf")


class SettingsError(Exception):
    """A settings file is wrong. The text names file and line."""


class _UnknownError(SettingsError):
    """A name that another version may know."""

    def __init__(self, node: yaml.Node, text: str) -> None:
        super().__init__(f"line {_line(node)}: {text}")
        self.node = node


class Unknown(NamedTuple):
    """An entry in a settings file that this version does not know."""

    line: int
    name: str  # such as "clean_code.colour" or "rules: cobol"


@dataclass(frozen=True)
class OwnRules:
    """A file with rules that belongs to the reviewed repository."""

    path: str
    only: tuple[str, ...] = ()  # patterns of files without which it does not matter, empty: it goes with every change
    text: str = ""  # from the target branch, see ``with_own_rules``


@dataclass(frozen=True)
class StatusNames:
    """What the requirements of a repository call the stages that the service knows. Upper and lower case are the same.

    A requirement whose status is not listed is not judged.

    @relation(REV-133, scope=class)
    """

    proposed: tuple[str, ...] = ("Proposed", "Draft")
    agreed: tuple[str, ...] = ("Agreed", "Approved", "Accepted")
    implemented: tuple[str, ...] = ("Implemented",)
    verified: tuple[str, ...] = ("Verified",)

    def stage(self, status: str) -> str:
        """Name of the field that lists a status, or an empty string."""
        return next((stage for stage in STAGES if status.casefold() in map(str.casefold, getattr(self, stage))), "")

    def lines(self) -> list[str]:
        return [f"{stage}: {', '.join(getattr(self, stage)) or 'this project has no such status'}" for stage in STAGES]

    def changed(self, found: dict[str, tuple[str, ...]]) -> StatusNames:
        """With the lists of a file. A name in them leaves the lists that the file does not have."""
        given = {name.casefold() for names in found.values() for name in names}
        return StatusNames(**{stage: found[stage] if stage in found else tuple(
            name for name in getattr(self, stage) if name.casefold() not in given) for stage in STAGES})


@dataclass(frozen=True)
class ScopeLimits:
    """From when on a ``@relation`` marker covers too much or too little. Experience of this project, no standard.

    @relation(REV-140, scope=class)
    """

    max_uids: int = 3  # at one function, or for a whole file
    max_places: int = 5  # in the code for one requirement, without tests
    long_function: int = 40  # lines up to which a block in a function makes no sense
    min_block: int = 5  # lines
    min_share: int = 80  # percent of the functions of a class or file that serve the requirement


#: In the order in which a requirement passes them.
STAGES = tuple(f.name for f in fields(StatusNames))


@dataclass(frozen=True)
class ReviewSettings:
    """What a repository can change."""

    enabled: bool = True
    language: str = "English"  # only the repository can change it
    model: str = "claude-sonnet-5-6"
    effort: str = "medium"
    clean_code: bool = True
    principles: tuple[str, ...] = tuple(PRINCIPLES)
    ignore: tuple[str, ...] = GENERATED
    need_parent: tuple[str, ...] | None = None  # patterns of UIDs, None: judged by the other requirements
    check_status: bool = False  # whether the status of requirements has to fit the change
    status_names: StatusNames = StatusNames()
    check_scope: bool = False  # whether @relation markers have to cover a sensible amount of code
    scope_limits: ScopeLimits = ScopeLimits()
    batch: tuple[str, ...] = ("outside",)  # whose automatic reviews use the Batch API
    after_push: bool = True  # whether a push after a review starts another one
    rules: tuple[str, ...] = ("openssf",)  # names of PACKS
    own_rules: tuple[OwnRules, ...] = ()  # only the repository can have them
    approve: bool = False  # whether the service approves pull requests, only where it writes comments
    not_approved: tuple[str, ...] = NOT_APPROVED
    only_people_approve: bool = False  # an unknown entry may forbid approvals, whatever ``approve`` says
    overruled: str = ""  # a second settings file in the repository, which has no effect
    unknown: tuple[Unknown, ...] = ()  # entries that were left out


@dataclass(frozen=True)
class Limits:
    """Dollars per window. ``month_starts_on`` is the billing day at Anthropic."""

    five_hours: float = 6.0
    week: float = 23.0
    month: float = 100.0
    month_starts_on: int = 1


@dataclass(frozen=True)
class GitHubSignIn:
    """Who may sign in to the web page with GitHub. ``client_id`` belongs to the GitHub App."""

    client_id: str
    client_secret_file: Path
    accounts: tuple[int | str, ...]


@dataclass(frozen=True)
class PasswordSignIn:
    """A name with a password for the web page, for when GitHub is not available."""

    hash: str = field(repr=False)
    name: str = "admin"


@dataclass(frozen=True)
class Settings:
    """What only the installation decides."""

    app_id: int
    private_key_file: Path
    repositories: tuple[str, ...]
    publish: tuple[str, ...] = ()  # repositories in which the service writes comments
    guide_model: str = "claude-haiku-5-5"
    deep_model: str = "claude-opus-5-6"
    url: str = GITHUB
    model_key_file: Path | None = None
    data: Path = Path("/data")
    control: Path = Path("/control")  # what a person has set on the web page
    lists: Path = LISTS  # what analysers compare with, a folder for every tool
    wake: Path = Path("/wake")  # which repositories a webhook has named
    actions: Path = Path("/actions")  # what programs ask for over the API
    tokens: Path = Path("/tokens")  # access tokens for the API, which people create on the web page
    checkers: Path | None = None
    poll_seconds: int = 60
    quiet_minutes: int = 5
    quiet_minutes_answered: int = 1  # once every open finding has an answer
    whole_start: str = "04:00"  # time that the web page suggests for a review of a whole repository
    authors: tuple[str, ...] = ("maintainers",)
    allow: tuple[int | str, ...] = ()  # numbers of accounts, or names in lower case
    block: tuple[int | str, ...] = ()
    commands: tuple[str, ...] = ("maintainers",)  # groups that may write commands in comments
    deep: tuple[str, ...] = ("maintainers",)  # groups that may also start a deep review
    models: tuple[str, ...] = ("claude-sonnet-5-6",)
    web_names: tuple[str, ...] = ()  # names besides the IP address under which the web page answers
    api_names: tuple[str, ...] = ()  # the same for the API
    web_address: str = ""  # address in the browser, GitHub sends people back to it
    github_sign_in: GitHubSignIn | None = None
    password: PasswordSignIn | None = None
    limits: Limits = field(default_factory=Limits)
    review: ReviewSettings = field(default_factory=ReviewSettings)
    unknown: tuple[Unknown, ...] = ()  # entries of the file that were left out


# A check gets a node of the YAML file and gives its value or raises an error with the line.
Check = Callable[[yaml.Node], Any]


def _line(node: yaml.Node) -> int:
    return node.start_mark.line + 1


def _fail(node: yaml.Node, text: str) -> SettingsError:
    return SettingsError(f"line {_line(node)}: {text}")


def _scalar(node: yaml.Node, tag: str, text: str) -> str:
    if not isinstance(node, yaml.ScalarNode) or node.tag != f"tag:yaml.org,2002:{tag}":
        raise _fail(node, f"expected {text}")
    return node.value


def _text(node: yaml.Node) -> str:
    value = _scalar(node, "str", "a text")
    if not value.strip() or "\n" in value:
        raise _fail(node, "expected a text in one line")
    return value


def _bool(node: yaml.Node) -> bool:
    value = _scalar(node, "bool", "true or false").lower()
    if value not in ("true", "false"):  # YAML 1.1 also reads "yes" and "off" as truth values.
        raise _fail(node, "expected true or false")
    return value == "true"


def _integer(low: int, high: int) -> Check:
    def check(node: yaml.Node) -> int:
        value = _scalar(node, "int", "a whole number")
        if not value.isdecimal() or not low <= int(value) <= high:
            raise _fail(node, f"expected a whole number from {low} to {high}")
        return int(value)
    return check


def _dollars(node: yaml.Node) -> float:
    if isinstance(node, yaml.ScalarNode) and re.fullmatch(r"\d{1,6}(\.\d+)?", node.value) and float(node.value) > 0:
        return float(node.value)
    raise _fail(node, "expected an amount in dollars above 0")


def _choice(*values: str) -> Check:
    def check(node: yaml.Node) -> str:
        value = _text(node)
        if value not in values:
            raise _UnknownError(node, f"unknown value {value!r}, possible: {', '.join(values)}")
        return value
    return check


def _pattern(expression: re.Pattern[str], text: str) -> Check:
    def check(node: yaml.Node) -> str:
        value = _text(node)
        if not expression.fullmatch(value):
            raise _fail(node, f"expected {text}")
        return value
    return check


def _account(node: yaml.Node) -> int | str:
    """A name in quotes stays a name, also one that only consists of digits."""
    if isinstance(node, yaml.ScalarNode):
        if node.tag == "tag:yaml.org,2002:int" and re.fullmatch(r"[1-9][0-9]{0,11}", node.value):
            return int(node.value)
        if node.tag == "tag:yaml.org,2002:str" and _LOGIN.fullmatch(node.value):
            return node.value.lower()
    raise _fail(node, "expected the name of a GitHub account or its number. "
                      "Put a name in quotes if YAML reads it as something else")


def _clock_time(node: yaml.Node) -> str:
    """YAML 1.1 reads 22:30 as a number, and 04:00 as a text."""
    match = isinstance(node, yaml.ScalarNode) and re.fullmatch(r"([01]?[0-9]|2[0-3]):([0-5][0-9])", node.value)
    if not match:
        raise _fail(node, "expected a time from 00:00 to 23:59, such as 04:00")
    return f"{int(match[1]):02}:{match[2]}"


def _list(check: Check, minimum: int = 0) -> Check:
    def check_all(node: yaml.Node) -> tuple[Any, ...]:
        if not isinstance(node, yaml.SequenceNode):
            raise _fail(node, "expected a list")
        if len(node.value) < minimum:
            raise _fail(node, "the list must not be empty")
        return tuple(dict.fromkeys(check(item) for item in node.value))
    return check_all


def _mapping(checks: dict[str, Check], required: tuple[str, ...] = ()) -> Check:
    def check(node: yaml.Node) -> dict[str, Any]:
        if not isinstance(node, yaml.MappingNode):
            raise _fail(node, f"expected settings such as {', '.join(checks)}")
        found: dict[str, Any] = {}
        for key, value in node.value:
            name = key.value if isinstance(key, yaml.ScalarNode) else "?"
            if name not in checks:
                raise _UnknownError(key, f"unknown setting {name!r}, possible: {', '.join(checks)}")
            if name in found:
                raise _fail(key, f"{name!r} is set twice")
            found[name] = checks[name](value)
        if missing := [name for name in required if name not in found]:
            raise _fail(node, f"missing: {', '.join(missing)}")
        return found
    return check


# git reads these as patterns of a pathspec, where a colon at the start has a meaning.
_GLOB = _pattern(re.compile(r"[^:/].*"), "a pattern relative to the repository, such as docs/**")
_STATUS = _mapping({"enabled": _bool, **dict.fromkeys(STAGES, _list(_text))})


def _status(node: yaml.Node) -> dict[str, Any]:
    found = _STATUS(node)
    names = [name.casefold() for stage in STAGES for name in found.get(stage, ())]
    if double := [name for name in names if names.count(name) > 1]:
        raise _fail(node, f"the status {double[0]!r} is listed twice")
    return found


_SCOPE = _mapping({"enabled": _bool, "max_uids": _integer(1, 100), "max_places": _integer(1, 1000),
                   "long_function": _integer(1, 10_000), "min_block": _integer(1, 1000), "min_share": _integer(1, 100)})
_CLEAN_CODE = _mapping({"enabled": _bool, "principles": _list(_choice(*PRINCIPLES), minimum=1)})
_REVIEW: dict[str, Check] = {
    "language": _pattern(re.compile(r"[A-Za-z][A-Za-z ()-]{1,39}"), "the English name of a language"),
    "effort": _choice(*EFFORTS),
    "clean_code": _CLEAN_CODE,
    "ignore": _list(_GLOB),
    "requirements": _mapping({"need_parent": _list(_pattern(re.compile(r"\S+"), "a pattern of UIDs, such as SYS-*")),
                              "status": _status, "scope": _SCOPE}),
    "batch": _list(_choice(*GROUPS)),
    "after_push": _bool,
    "rules": _list(_choice(*PACKS)),
    "approve": _mapping({"enabled": _bool, "not_files": _list(_GLOB)}),
}
_OWN_RULES = _mapping({
    "file": _pattern(re.compile(rf"{re.escape(REPO_FOLDER)}/rules/(?!(.*/)?\.\.?/).*[^/]\.md"),
                     f"a Markdown file below {REPO_FOLDER}/rules, such as {REPO_FOLDER}/rules/api.md"),
    "paths": _list(_GLOB, minimum=1),
}, required=("file",))


def _rules(node: yaml.Node) -> tuple[str | OwnRules, ...]:
    """Names of additional rules, and files with rules of the repository."""
    files: set[str] = set()

    def check(item: yaml.Node) -> str | OwnRules:
        if not isinstance(item, yaml.MappingNode):
            return _choice(*PACKS)(item)
        names = [key.value for key, _ in item.value]
        if "file" not in names and any(name != "paths" for name in names):
            raise _UnknownError(item, "unknown kind of rules, expected a name or a file")
        found = _OWN_RULES(item)
        if found["file"] in files:
            raise _fail(item, f"{found['file']} is listed twice")
        files.add(found["file"])
        return OwnRules(found["file"], found.get("paths", ()))
    return _list(check)(node)


_INSTALLATION = _mapping({
    "github": _mapping({
        "app_id": _integer(1, 10**12), "private_key_file": _text,
        "url": _pattern(re.compile(r"https://[A-Za-z0-9.-]+(:\d+)?"),
                        "an address such as https://github.example.com, without a path"),
    }, required=("app_id", "private_key_file")),
    "anthropic": _mapping({"api_key_file": _text}, required=("api_key_file",)),
    "repositories": _list(_pattern(REPOSITORY, "a repository as owner/name"), minimum=1),
    "publish": _list(_pattern(REPOSITORY, "a repository as owner/name")),
    "guide": _mapping({"model": _choice(*SMALL_PRICES, *PRICES)}),
    "deep": _mapping({"model": _choice(*PRICES)}),
    "data": _text,
    "control": _text,
    "lists": _text,
    "wake": _text,
    "tokens": _text,
    "actions": _text,
    "checkers": _text,
    "poll_seconds": _integer(20, 3600),
    "quiet_minutes": _integer(0, 1440),
    "quiet_minutes_answered": _integer(0, 1440),
    "whole_repository": _mapping({"start_at": _clock_time}),
    "people": _mapping({"authors": _list(_choice(*GROUPS)), "allow": _list(_account), "block": _list(_account),
                        "commands": _list(_choice(*GROUPS)), "deep": _list(_choice(*GROUPS))}),
    "models": _list(_choice(*PRICES), minimum=1),
    "limits": _mapping({"five_hours": _dollars, "week": _dollars, "month": _dollars,
                        "month_starts_on": _integer(1, 28)}),
    "review": _mapping({**_REVIEW, "model": _choice(*PRICES)}),
    "api": _mapping({"names": _list(_pattern(re.compile(r"[a-z0-9.-]+"), "a name such as clawdigger-api.lan"))}),
    "web": _mapping({
        "names": _list(_pattern(re.compile(r"[a-z0-9.-]+"), "a name such as clawdigger.lan")),
        "address": _pattern(re.compile(r"https?://[a-z0-9.-]+(:\d+)?"),
                            "an address such as https://clawdigger.example.com, without a path"),
        "sign_in": _mapping({
            "github": _mapping({
                "client_id": _pattern(re.compile(r"[A-Za-z0-9._-]+"), "the client ID of the GitHub App"),
                "client_secret_file": _text, "accounts": _list(_account, minimum=1),
            }, required=("client_id", "client_secret_file", "accounts")),
            "password": _mapping({
                "name": _pattern(re.compile(r"\S{1,50}"), "a name without spaces"),
                "hash": _pattern(re.compile(r"v1:[A-Za-z0-9_-]{22}==:[A-Za-z0-9_-]{43}="),
                                 "the output of: clawdigger password"),
            }, required=("hash",)),
        }),
    }),
}, required=("github", "repositories"))


def _compose(text: str) -> yaml.Node | None:
    if len(text) > _MAX_FILE:
        raise SettingsError("line 1: the file is too long")
    try:
        # An alias would make a short file arbitrarily large, and nothing here needs one.
        for token in yaml.scan(text, Loader=yaml.SafeLoader):
            if isinstance(token, yaml.AliasToken):
                raise SettingsError(f"line {token.start_mark.line + 1}: aliases are not possible")
        return yaml.compose(text, Loader=yaml.SafeLoader)
    except yaml.MarkedYAMLError as error:
        mark = error.problem_mark or error.context_mark
        raise SettingsError(f"line {mark.line + 1 if mark else 1}: {error.problem}") from error
    except (yaml.YAMLError, RecursionError) as error:
        raise SettingsError(f"line 1: {error}") from error


def _known(root: yaml.Node, check: Check) -> tuple[dict[str, Any], tuple[Unknown, ...]]:
    """What ``check`` gives without the entries that it does not know, and these entries.

    @relation(REV-136, scope=function)
    """
    unknown: list[Unknown] = []
    while True:
        try:
            return check(root), tuple(unknown)
        except _UnknownError as error:
            if len(unknown) == _MAX_UNKNOWN:  # every one needs another pass
                raise _fail(error.node, f"more than {_MAX_UNKNOWN} unknown entries") from error
            name = " ".join((_take_out(root, error.node) or "?").split())
            unknown.append(Unknown(_line(error.node), name[:80]))


def _take_out(node: yaml.Node, gone: yaml.Node) -> str | None:
    """Removes the name or value ``gone`` below ``node`` and gives its place, ``None`` if it is not there.

    A list that has nothing left goes as well, so that the default holds instead of an empty list.
    """
    if isinstance(node, yaml.SequenceNode):
        if gone not in node.value:
            return next(filter(None, (_take_out(item, gone) for item in node.value)), None)
        node.value.remove(gone)
        return f": {_shown(gone)}"
    if not isinstance(node, yaml.MappingNode):
        return None
    for entry in node.value:
        key, value = entry
        if key is gone or value is gone:
            place = "" if key is gone else f": {_shown(value)}"
            node.value.remove(entry)
        elif (inner := _take_out(value, gone)) is None:
            continue
        else:
            place = inner
            if isinstance(value, yaml.SequenceNode) and not value.value:
                node.value.remove(entry)
        return _shown(key) + (place if not place or place.startswith(":") else f".{place}")
    return None


def _shown(node: yaml.Node) -> str:
    if isinstance(node, yaml.MappingNode):
        return f"{{{', '.join(_shown(key) for key, _ in node.value)}}}"
    return str(node.value) if isinstance(node, yaml.ScalarNode) else "?"


def _review(base: ReviewSettings, found: dict[str, Any]) -> ReviewSettings:
    values = {key: value for key, value in found.items() if key in {f.name for f in fields(ReviewSettings)}}
    values.pop("clean_code", None)
    clean = found.get("clean_code", {})
    if "enabled" in clean:
        values["clean_code"] = clean["enabled"]
    if "principles" in clean:
        values["principles"] = clean["principles"]
    if "need_parent" in found.get("requirements", {}):
        values["need_parent"] = found["requirements"]["need_parent"]
    if status := found.get("requirements", {}).get("status"):
        values["check_status"] = status.pop("enabled", base.check_status)
        values["status_names"] = base.status_names.changed(status)
    if scope := found.get("requirements", {}).get("scope"):
        values["check_scope"] = scope.pop("enabled", base.check_scope)
        values["scope_limits"] = replace(base.scope_limits, **scope)
    approve = values.pop("approve", {})
    values |= {name: approve[key] for name, key in (("approve", "enabled"), ("not_approved", "not_files")) if key in approve}
    if "rules" in found:
        values["rules"] = tuple(rule for rule in found["rules"] if isinstance(rule, str))
        values["own_rules"] = tuple(rule for rule in found["rules"] if isinstance(rule, OwnRules))
    if REPO_FILE in values.get("not_approved", ()):  # Lists from before there was the folder mean it, too.
        values["not_approved"] = tuple(dict.fromkeys((*values["not_approved"], f"{REPO_FOLDER}/**")))
    if "ignore" in found:  # Adds to the list, so that generated files stay excluded.
        values["ignore"] = tuple(dict.fromkeys((*base.ignore, *found["ignore"])))
    return replace(base, **values)


def _web(found: dict[str, Any]) -> dict[str, Any]:
    address = found.get("address", "")
    names = found.get("names", ())
    if address:
        names = (*names, urlsplit(address).hostname)
    values: dict[str, Any] = {"web_names": names, "web_address": address}
    if "sign_in" not in found:
        return values
    github, password = (found["sign_in"].get(key) for key in ("github", "password"))
    if not github and not password:  # An empty block must not leave the page open.
        raise SettingsError("web.sign_in needs github, password or both")
    if github:
        if not address:
            raise SettingsError("web.sign_in.github needs web.address, because GitHub sends people back to it")
        values["github_sign_in"] = GitHubSignIn(**github | {"client_secret_file": Path(github["client_secret_file"])})
    if password:
        values["password"] = PasswordSignIn(**password)
    return values


def installation(text: str) -> Settings:
    """Reads the file of the installation.

    @relation(REV-136, scope=function)
    """
    node = _compose(text)
    if node is None:
        raise SettingsError("line 1: the file is empty")
    found, left_out = _known(node, _INSTALLATION)
    github, people = found["github"], found.get("people", {})
    if found.get("review", {}).pop("language", None):  # older versions had it
        log.warning("review.language has no effect any more: set the language in %s of a repository", REPO_FILE)
    review = _closed(_review(ReviewSettings(), found.get("review", {})), left_out)
    models = found.get("models", (review.model,))
    if any(entry.name.startswith("review.model:") for entry in left_out) and review.model not in models:
        review = replace(review, model=models[0])  # the default is not allowed here
    if review.model not in models:
        raise SettingsError(f"review.model {review.model} is missing in the list of models")
    publish = found.get("publish", ())
    if unknown := [name for name in publish if name not in found["repositories"]]:
        raise SettingsError(f"publish: {unknown[0]} is missing in the list of repositories")
    values: dict[str, Any] = {
        "publish": publish,
        "app_id": github["app_id"], "private_key_file": Path(github["private_key_file"]),
        "repositories": found["repositories"], "models": models, "review": review,
        "limits": Limits(**found.get("limits", {})), "unknown": left_out, **people,
    }
    if "anthropic" in found:
        values["model_key_file"] = Path(found["anthropic"]["api_key_file"])
    if "model" in found.get("guide", {}):
        values["guide_model"] = found["guide"]["model"]
    if "model" in found.get("deep", {}):
        values["deep_model"] = found["deep"]["model"]
    values |= _web(found.get("web", {}))
    values["api_names"] = found.get("api", {}).get("names", ())
    if "url" in github:
        values["url"] = github["url"]
    if "start_at" in found.get("whole_repository", {}):
        values["whole_start"] = found["whole_repository"]["start_at"]
    values |= {key: Path(found[key]) for key in ("data", "control", "lists", "wake", "tokens", "actions", "checkers") if key in found}
    values |= {key: found[key] for key in ("poll_seconds", "quiet_minutes", "quiet_minutes_answered") if key in found}
    return Settings(**values)


def for_repository(settings: Settings, text: str | None, path: str = REPO_FILE) -> ReviewSettings:
    """The settings for one repository. ``text`` is its file ``path`` from the target branch.

    @relation(REV-030, REV-136, scope=function)
    """
    if text is None:
        return settings.review
    check = _mapping({"enabled": _bool, **_REVIEW, "rules": _rules, "model": _allowed(settings.models)})
    try:
        node = _compose(text)
        if node is None:
            return settings.review
        found, unknown = _known(node, check)
        return _closed(replace(_review(settings.review, found), unknown=unknown), (*settings.unknown, *unknown))
    except SettingsError as error:
        raise SettingsError(f"{path}, {error}") from error


def approval_unclear(unknown: Iterable[Unknown]) -> bool:
    """Whether one of the entries is about approvals. Then only a person approves."""
    return any(re.match(r"(review\.)?approve\b", entry.name) for entry in unknown)


def _closed(review: ReviewSettings, unknown: Iterable[Unknown]) -> ReviewSettings:
    """An unknown entry may forbid an approval."""
    return replace(review, only_people_approve=True) if approval_unclear(unknown) else review


def _allowed(models: tuple[str, ...]) -> Check:
    def check(node: yaml.Node) -> str:
        value = _choice(*PRICES)(node)
        if value not in models:
            raise _fail(node, f"the installation does not allow {value}, possible: {', '.join(models)}")
        return value
    return check


def with_own_rules(settings: ReviewSettings, read: Callable[[str], str | None]) -> ReviewSettings:
    """Adds the texts of the rules. ``read`` gives a file of the target branch, or ``None`` if there is none.

    A missing file is an error, because otherwise nobody would notice that its rules do not hold.

    @relation(REV-105, scope=function)
    """
    found = []
    for rules in settings.own_rules:
        text = read(rules.path)
        if text is None or not text.strip():
            raise SettingsError(f"{rules.path}: the file with rules {'does not exist' if text is None else 'is empty'}")
        found.append(replace(rules, text=text.strip()))
    if (size := sum(len(rules.text) for rules in found)) > MAX_OWN_RULES:
        raise SettingsError(f"{REPO_FOLDER}/rules: the rules have {size} characters, at most {MAX_OWN_RULES} are possible")
    return replace(settings, own_rules=tuple(found))
