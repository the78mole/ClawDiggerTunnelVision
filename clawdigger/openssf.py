"""Compares a repository with criteria of the OpenSSF Scorecard and Baseline, without a language model.

A pull request gets a finding for what it takes away. What was missing before is no finding. The review of a whole
repository gets a table instead. Only files count here, so a criterion that depends on settings of GitHub stays open.
"""

from __future__ import annotations

import re
from collections.abc import Callable, Iterable, Iterator, Sequence
from dataclasses import dataclass, replace
from pathlib import PurePosixPath

import yaml

from clawdigger.snapshot import EMPTY, Snapshot

#: Name of this check in findings.
NAME = "OpenSSF"
MAX_WORKFLOW = 200_000  # bytes
MAX_NAME = 300  # characters of the name of an action
MAX_SHOWN = 10  # files for one criterion
PROGRAM_START = 64_000  # bytes that tell whether a file is a program

#: The criteria that a change can take away: text and severity of the finding.
LOST = {
    "security-policy": ("The security policy is gone. Nobody can see any more how to report a vulnerability in private.", "low"),
    "license": ("The license is gone. Without one, nobody may use the code.", "low"),
    "contributing": ("The guide for contributors is gone.", "low"),
    "updates": ("The settings of Dependabot or Renovate are gone. Updates of dependencies no longer come by themselves.", "low"),
    "fuzzing": ("The fuzzing is gone.", "low"),
    "sast": ("The security analysis of the code (SAST) no longer runs in the workflows.", "medium"),
    "signing": ("The workflows still publish releases, but no longer sign them.", "medium"),
}
PROGRAM = "This file is a compiled program. Nobody can review it or see whether it belongs to the source code."

#: Names of the criteria in the table.
NAMES = {
    "security-policy": "Security policy", "license": "License", "contributing": "Guide for contributors",
    "updates": "Automatic updates of dependencies", "sast": "Security analysis of the code (SAST)", "fuzzing": "Fuzzing",
    "signing": "Signed releases", "binaries": "No compiled programs in the repository", "branches": "Protection of the main branch",
}
STATES = {"met": "met", "missing": "missing", "unknown": "cannot be seen in the files"}
#: What the table says about a criterion that is not met.
NOTES = {
    "security-policy": "A file SECURITY.md says how to report a vulnerability in private. GitHub also takes one from "
                       "the repository .github of the account.",
    "license": "A file LICENSE belongs in the top folder.",
    "contributing": "A file CONTRIBUTING.md explains how to contribute.",
    "updates": "There are no settings of Dependabot or Renovate.",
    "sast": "No workflow runs a known tool. CodeQL can also be switched on in the settings on GitHub.",
    "fuzzing": "There is no known fuzzing tool in the code. OSS-Fuzz keeps its settings elsewhere.",
    "signing": "The workflows publish releases, but do not sign them.",
    "no-releases": "No workflow publishes releases.",
    "binaries": "Nobody can review compiled programs.",
    "branches": "This stands in the settings on GitHub, under Rules.",
}

_DOCUMENT = r"(\.(md|markdown|rst|adoc|txt))?"
_POLICY = re.compile(rf"(\.github/|docs/|\.well-known/)?security{_DOCUMENT}", re.IGNORECASE)
_CONTRIBUTING = re.compile(rf"(\.github/|docs/)?contributing{_DOCUMENT}", re.IGNORECASE)
_LICENSE_WORDS = {"license", "licence", "unlicense", "copying", "copyright"}
_OTHER_WORDS = {"third", "thirdparty", "3rd", "header"}  # the license of something else
_CODE = {".py", ".go", ".js", ".ts", ".json", ".yml", ".yaml", ".rs", ".java", ".c", ".h", ".sh", ".tmpl", ".lock"}
_UPDATES = {
    ".github/dependabot.yml", ".github/dependabot.yaml",
    *(f"{folder}renovate.{ending}" for folder in ("", ".github/", ".gitlab/") for ending in ("json", "json5")),
    ".renovaterc", ".renovaterc.json", ".renovaterc.json5",
    *(f"{folder}{name}" for folder in ("", ".github/", ".config/") for name in ("scala-steward.conf", ".scala-steward.conf")),
}

_WORKFLOW = re.compile(r"\.github/(workflows/[^/]+|actions/.+/action|actions/action)\.ya?ml")
#: Settings of other services that run checks or releases. They are only searched as text.
_OTHER_CI = re.compile(
    r"\.gitlab-ci\.yml|azure-pipelines\.ya?ml|\.circleci/config\.yml|Jenkinsfile|\.travis\.yml|\.?goreleaser\.ya?ml"
    r"|\.pre-commit-config\.yaml")
_SAST = re.compile(
    # "upload-sarif" alone only shows results, for example those of Scorecard.
    r"github/codeql-action/(init|analyze)@|\bcodeql database\b|\bsonar(source|cloud|qube|-scanner)|\bsemgrep\b|\bbandit\b"
    r"|\bgosec\b|\bbrakeman\b|\bflawfinder\b|\bcheckmarx\b|\bveracode\b|\bfortify\b|\bsnyk code\b|\bdevskim\b"
    r"|\bcoverity\b|\bsast\b|/codeql[\w.-]*\.ya?ml", re.IGNORECASE)
_SIGNING = re.compile(
    r"\bcosign (sign|attest)|sigstore/gh-action-sigstore-python|actions/attest\b|slsa-github-generator"
    r"|\bgpg2?\b[^\n]{0,200}(--detach-sig|--clear-?sign|--sign\b|-[a-z]*b\b)|\bminisign\b[^\n]{0,200} -S"
    r"|--(provenance|attestations)\b(?![= ]+[\"']?(false|0)\b)|^(docker_|binary_)?signs:"
    r"|pypa/gh-action-pypi-publish(?![^\n]* without attestations)", re.IGNORECASE | re.MULTILINE)
_RELEASE = re.compile(
    r"\bgh release (create|upload)\b|action-gh-release|ncipollo/release-action|goreleaser|actions/create-release"
    r"|pypa/gh-action-pypi-publish|\b(npm|cargo|uv|poetry|pnpm) publish\b|\btwine upload\b|semantic-release", re.IGNORECASE)
#: A word to look for, the line that it has to stand in, and the endings of the files.
_FUZZING = (
    ("testing.F", re.compile(r"\s*func\s+Fuzz\w*\s*\("), {".go"}),
    ("LLVMFuzzerTestOneInput", re.compile(r"(?!\s*(//|\*|#)).*\bLLVMFuzzerTestOneInput\s*\("), {".c", ".cc", ".cpp", ".cxx", ".swift"}),
    ("libfuzzer_sys", re.compile(r"\s*(#\[\w+\]\s*)?(use|extern)\b"), {".rs"}),
    ("atheris", re.compile(r"\s*(import|from)\s+atheris\b"), {".py"}),
    ("jazzer", re.compile(r"\s*import\s"), {".java", ".kt"}),
    ("fast-check", re.compile(r".*(from|require\()\s*['\"]"), {".js", ".jsx", ".mjs", ".ts", ".tsx"}),
)
_FOREIGN = {"vendor", "third_party", "third-party", "node_modules"}

#: As in Scorecard, together with the content, because people also use these endings for text.
_PROGRAMS = {
    ".crx", ".deb", ".dex", ".dey", ".elf", ".o", ".a", ".so", ".macho", ".iso", ".class", ".jar", ".bundle", ".dylib",
    ".lib", ".msi", ".dll", ".drv", ".efi", ".exe", ".ocx", ".pyc", ".pyo", ".par", ".rpm", ".wasm", ".whl",
}
_MAGIC = (b"\x7fELF", b"\0asm", b"!<arch>\n", b"dex\n", b"\xca\xfe\xba\xbe", b"\xfe\xed\xfa\xce", b"\xfe\xed\xfa\xcf",
          b"\xce\xfa\xed\xfe", b"\xcf\xfa\xed\xfe")
_WRAPPER = re.compile(r"gradle/(actions/(wrapper-validation|setup-gradle)|wrapper-validation-action)@")


@dataclass(frozen=True)
class Problem:
    """What a change takes away, or a program that it brings along. It concerns the file as a whole."""

    rule: str
    path: str
    text: str
    severity: str


@dataclass(frozen=True)
class Criterion:
    """A row of the table."""

    name: str  # one of NAMES
    state: str  # one of STATES
    note: str = ""  # one of NOTES
    files: tuple[str, ...] = ()  # where it stands, or the programs


def first_files(files: Sequence[str]) -> tuple[Sequence[str], int]:
    """What a table shows, and the number of the others."""
    return files[:MAX_SHOWN], max(0, len(files) - MAX_SHOWN)


def _get(node: yaml.Node | None, name: str) -> yaml.Node | None:
    pairs = node.value if isinstance(node, yaml.MappingNode) else ()
    return next((value for key, value in pairs if isinstance(key, yaml.ScalarNode) and key.value == name), None)


def _word(node: yaml.Node | None) -> str:
    return node.value if isinstance(node, yaml.ScalarNode) else ""


def _values(node: yaml.Node | None) -> list[yaml.Node]:
    if isinstance(node, yaml.MappingNode):
        return [value for _key, value in node.value]
    return node.value if isinstance(node, yaml.SequenceNode) else []


def _runs(node: yaml.Node) -> bool:
    """Whether a job or step is not switched off by ``if: false``."""
    return _word(_get(node, "if")).strip().removeprefix("${{").removesuffix("}}").strip().lower() != "false"


def _without_comments(text: str) -> str:
    return "\n".join(line for line in text.split("\n") if not line.lstrip().startswith("#"))


def commands(data: bytes) -> tuple[str, bool]:
    """What a workflow or an action runs, and whether it also starts without a person."""
    try:
        root = yaml.compose(data, Loader=getattr(yaml, "CSafeLoader", yaml.SafeLoader))
    except (yaml.YAMLError, RecursionError, ValueError):
        return "", False
    events = _get(root, "on")
    names = ([_word(key) for key, _value in events.value] if isinstance(events, yaml.MappingNode)
             else [_word(event) for event in _values(events)] or [_word(events)])
    found: list[str] = []
    seen: set[int] = set()  # aliases can name the same job, step or script thousands of times

    def is_new(node: yaml.Node | None) -> bool:
        known = node is None or id(node) in seen
        seen.add(id(node))
        return not known

    for job in [*_values(_get(root, "jobs")), *filter(None, [_get(root, "runs")])]:
        if not is_new(job) or not _runs(job):
            continue
        steps = _get(job, "steps")
        for step in [job, *(_values(steps) if is_new(steps) else [])]:
            if step is not job and not is_new(step) or not _runs(step):
                continue
            uses, run = _get(step, "uses"), _get(step, "run")
            if uses:
                plain = _word(_get(_get(step, "with"), "attestations")).lower() == "false"
                found.append(_word(uses)[:MAX_NAME] + (" without attestations" if plain else ""))
            if is_new(run):
                found.append(_without_comments(_word(run)))
    return "\n".join(filter(None, found)), set(names) != {"workflow_dispatch"}


def _is_license(path: str) -> bool:
    if path.startswith(("LICENSES/", "LICENSE/")):
        return True
    words = set(re.split(r"[-_.]", path.lower()))
    return ("/" not in path and bool(words & _LICENSE_WORDS) and not words & _OTHER_WORDS
            and PurePosixPath(path).suffix.lower() not in _CODE)


def _fuzzing(snapshot: Snapshot, paths: Iterable[str]) -> Iterator[str]:
    yield from (path for path in paths if path.startswith(".clusterfuzzlite/"))
    for word, line, endings in _FUZZING:
        for path, _number, text in snapshot.word(word):
            place = PurePosixPath(path)
            if place.suffix.lower() in endings and not _FOREIGN & set(place.parts) and line.match(text):
                yield path


def _evidence(snapshot: Snapshot) -> dict[str, list[str]]:
    """The files of a commit in which each criterion is met, also for "releases" and "wrapper"."""
    paths = [path for path, entry in snapshot.tree.items() if entry.regular and entry.size]
    chosen: dict[str, Callable[[str], object]] = {
        "security-policy": _POLICY.fullmatch, "license": _is_license, "contributing": _CONTRIBUTING.fullmatch,
        "updates": _UPDATES.__contains__}
    found = {name: [path for path in paths if fits(path)] for name, fits in chosen.items()}
    found["fuzzing"] = list(dict.fromkeys(_fuzzing(snapshot, paths)))
    found |= {name: [] for name in ("sast", "signing", "releases", "wrapper")}
    wanted = [path for path in paths if snapshot.tree[path].size <= MAX_WORKFLOW
              and (_WORKFLOW.fullmatch(path) or _OTHER_CI.fullmatch(path))]
    for path, data in snapshot.contents(wanted).items():
        text, alone = (commands(data) if _WORKFLOW.fullmatch(path)
                       else (_without_comments(data.decode("utf-8", "replace")), True))
        for name, pattern in (("sast", _SAST), ("signing", _SIGNING), ("releases", _RELEASE), ("wrapper", _WRAPPER)):
            if pattern.search(text) and (alone or name != "sast"):  # people often start a release by hand
                found[name].append(path)
    return found


def _is_program(name: str, data: bytes) -> bool:
    if data.startswith(_MAGIC):
        return True
    if data.startswith(b"MZ"):
        start = int.from_bytes(data[60:64], "little")
        if data[start:start + 4] == b"PE\0\0":
            return True
    return PurePosixPath(name).suffix.lower() in _PROGRAMS and b"\0" in data[:8000]


def _programs(snapshot: Snapshot, paths: Iterable[str], wrapper_checked: bool) -> list[str]:
    """Compiled programs. What looks like one by its name, has no ending or can be executed is opened."""
    found = []
    for path in paths:
        entry, place = snapshot.tree[path], PurePosixPath(path)
        named = place.suffix.lower() in _PROGRAMS
        if not entry.regular or not (named or not place.suffix or entry.mode == "100755"):
            continue
        if wrapper_checked and place.name == "gradle-wrapper.jar":
            continue
        if _is_program(path, snapshot.beginning(path, PROGRAM_START)):
            found.append(path)
    return found


def worsened(snapshot: Snapshot) -> list[Problem]:
    """What the whole change takes away, and the programs that it adds.

    @relation(REV-134, scope=function)
    """
    before = replace(snapshot, base=EMPTY, head=snapshot.base, since="", only=(), ignore=())
    old, new = _evidence(before), _evidence(snapshot)
    problems = [Problem(rule, old[rule][0], text, severity) for rule, (text, severity) in LOST.items()
                if old[rule] and not new[rule] and (rule != "signing" or new["releases"])]
    change = replace(snapshot, since="")
    added = [path for path in change.changed_files if path not in before.tree and path not in change.renamed_files]
    return problems + [Problem("binaries", path, PROGRAM, "medium")
                       for path in _programs(snapshot, added, bool(new["wrapper"]))]


def criteria(snapshot: Snapshot) -> list[Criterion]:
    """The table for a whole repository.

    @relation(REV-135, scope=function)
    """
    found = _evidence(snapshot)
    programs = _programs(snapshot, replace(snapshot, only=()).changed_files, bool(found["wrapper"]))
    rows = []
    for name in NAMES:
        if name == "branches":
            rows.append(Criterion(name, "unknown", name))
        elif name == "binaries":
            rows.append(Criterion(name, "missing", name, tuple(programs)) if programs else Criterion(name, "met"))
        elif found[name]:
            rows.append(Criterion(name, "met", "", tuple(found[name])))
        elif name == "signing" and not found["releases"]:
            rows.append(Criterion(name, "unknown", "no-releases"))
        else:
            # CodeQL has a switch on GitHub that leaves nothing in the files.
            rows.append(Criterion(name, "unknown" if name == "sast" else "missing", name))
    return rows
