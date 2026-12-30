"""Tests for the connected analysers. Those that are not installed are skipped, except in the CI."""

from __future__ import annotations

from pathlib import Path

import pytest
from test_review import change, needs, repo  # noqa: F401

from clawdigger import analysers, syntax
from clawdigger.settings import PACKS

PAGE = """<!doctype html>
<html lang="en"><head><title>x</title>
<style>
a { colr: red }
</style></head><body>
<button onclick="x()">x</button>
<script>
let a = 0;
debugger;
</script></body></html>
"""
SCRIPT = "for f in $(ls *.txt); do rm \"$f\"; done"
WORKFLOW = f"""on: push
jobs:
  a:
    runs-on: my-own-runner
    steps:
      - run: |
          echo hi
          {SCRIPT}
      - run: {SCRIPT}
      - run: echo $HOME
"""


def messages(repo: Path, name: str, files: dict[str, str]) -> list[tuple[str, int, str]]:  # noqa: F811
    chosen = [analyser for analyser in analysers.ANALYSERS if analyser.name == name]
    needs(chosen[0].needs or chosen[0].command[0])
    reports = analysers.run(change(repo, files), chosen, packs=tuple(PACKS))
    assert [report.state for report in reports] == ["ran"] * len(reports)
    return [(m.path, m.line, m.rule) for report in reports for m in report.messages]


def test_scripts_and_styles_inside_html(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    assert messages(repo, "biome", {"a.html": PAGE}) == [
        ("a.html", 4, "lint/correctness/noUnknownProperty"), ("a.html", 9, "lint/suspicious/noDebugger")]


def test_html_template_is_not_a_syntax_error(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    broken = "<div>\n</span>\n"
    assert messages(repo, "biome", {"a.html": broken}) == [("a.html", 2, "syntax")]
    assert messages(repo, "biome", {"b.html": "{% if a %}" + broken + "{% endif %}"}) == []


def test_configuration_file_of_the_pull_request_is_checked_but_not_used(repo: Path) -> None:  # noqa: F811
    """@relation(REV-018, scope=function)"""
    needs("biome")
    needs("oxlint")
    files = {"a.html": PAGE, "biome.json": '{"linter": {"enabled": false}}', "a.vue": "<script>\ndebugger;\n</script>\n",
             ".oxlintrc.json": '{"rules": {"no-debugger": "off"}}'}
    reports = {r.tool: r for r in analysers.run(change(repo, files))}
    assert reports["syntax"].files == 2
    for name, count in (("biome", 2), ("oxlint", 1)):
        assert len(reports[name].messages) == count


def test_script_block_of_vue(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    assert messages(repo, "oxlint", {"a.vue": "<script>\ndebugger;\n</script>\n"}) == [
        ("a.vue", 2, "eslint(no-debugger)")]


def test_shell_in_workflows(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    needs("shellcheck")
    path = ".github/workflows/a.yml"
    # The unquoted $HOME is only a note and is left out.
    assert messages(repo, "actionlint", {path: WORKFLOW}) == [(path, 8, "SC2045"), (path, 9, "SC2045")]


def test_zsh_is_read_but_not_run(repo: Path, tmp_path: Path) -> None:  # noqa: F811
    """@relation(REV-017, scope=function)"""
    mark = tmp_path / "mark"
    good = f"#!/bin/zsh\ntouch {mark}\nfor f (*.txt(N)) {{ x=$(touch {mark}) }}\n"
    files = {"good.zsh": good, "bad.zsh": "a=1\n}\n", ".zshrc": "a=1\nb=2\n}\n", "tool": "#!/usr/bin/env zsh\n}\n"}
    assert sorted(messages(repo, "zsh", files)) == [(".zshrc", 3, "syntax"), ("bad.zsh", 2, "syntax"),
                                                    ("tool", 2, "syntax")]
    assert not mark.exists()


def test_first_line_decides_which_shell(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    snapshot = change(repo, {"a.sh": "#!/bin/zsh\n", "b": "#!/usr/bin/env bash\n", "c.sh": "a=1\n", "d": "text\n"})
    files = {report.tool: report.files for report in analysers.run(snapshot)}
    assert files == {"zsh": 1, "shellcheck": 2}


def test_syntax_error_outside_the_changed_lines_is_kept(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    good = '{\n "a": [\n  1\n ],\n "b": 2\n}\n'
    assert messages(repo, "syntax", {"a.json": good, "[x].json": good}) == []
    broken = good.replace(" ],\n", "")
    assert messages(repo, "syntax", {"a.json": broken, "[x].json": broken}) == [
        ("[x].json", 4, "syntax"), ("a.json", 4, "syntax")]


def test_file_that_was_broken_before_is_not_reported(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    broken = '{\n "a": 1\n "b": 2,\n "c": 3\n}\n'
    assert messages(repo, "syntax", {"a.json": broken}) == [("a.json", 3, "syntax")]
    assert messages(repo, "syntax", {"a.json": broken.replace("3\n", "4\n")}) == []


@pytest.mark.parametrize(("path", "text", "line"), [
    ("a.json", '{"a": 1,}', 1),
    ("a.json", '\ufeff{"a": "// no comment"}', None),
    ("a.json", '// comment\n{"a": "x,]", /* b */ "c": [1,],}', None),
    ("a.json", '// comment\n{"a": 1\n"b": 2}', 3),
    ("tsconfig.json", '{"a": 1,}', None),
    ("a.json", "[" * 200_000, 1),
    ("a.yaml", "a: 1\nb: [1, 2\nc: 3\n", 3),
    ("a.yaml", "a: !custom 1\n---\nb: &x [1]\nc: *x\n", None),
    ("a.yaml", "{{ if .Values.a }}\na: b\n{{ end }}\n", None),
    ("a.yml", "a: ${{ b }}\nb: [\n", 3),
    ("a.xml", "<a>\n<b>\n</a>\n", 3),
    ("a.xml", "<a x:b='1'/>", 1),
    ("a.svg", "<svg xmlns='http://www.w3.org/2000/svg'/>", None),
])
def test_syntax_of_data_files(path: str, text: str, line: int | None) -> None:
    """@relation(REV-003, scope=function)"""
    error = syntax.check(path, text.encode())
    assert (error and error[0]) == line


def test_external_entity_is_not_opened(tmp_path: Path) -> None:
    """@relation(REV-017, scope=function)"""
    missing = (tmp_path / "missing").as_uri()
    text = f'<!DOCTYPE a [<!ENTITY x SYSTEM "{missing}">]>\n<a>&x;</a>\n'
    assert syntax.check("a.xml", text.encode()) is None


ENTITY = "entity a is port ({}); end entity;\n"


@pytest.mark.parametrize(("text", "line"), [
    ("library ieee;\nuse work.unknown.all;\n" + ENTITY.format("x : in missing_type"), None),  # other files are missing
    (ENTITY.format("sequence : in bit"), None),  # a reserved word since VHDL-2008
    ("entity a is end;\narchitecture r of a is begin\n  process (all) begin end process;\nend;\n", None),  # only since 2008
    ("entity a is\nend entity;\narchitecture r of a is begin\n  process begin\n    null\n  end process;\nend;\n", 5),
])
def test_syntax_of_vhdl(repo: Path, text: str, line: int | None) -> None:  # noqa: F811
    """@relation(REV-062, scope=function)"""
    assert messages(repo, "ghdl", {"a.vhd": text}) == ([("a.vhd", line, "syntax")] if line else [])


def test_analysers_of_additional_rules_have_to_be_switched_on(repo: Path) -> None:  # noqa: F811
    """@relation(REV-060, scope=function)"""
    snapshot = change(repo, {"a.vhd": "x\n", "a.ino": "int x;\n"})

    def tools(*packs: str) -> list[str]:
        return [report.tool for report in analysers.run(snapshot, check=lambda *_: [], packs=packs)]

    assert (tools(), tools("vhdl"), tools("arduino", "embedded")) == ([], ["ghdl"], ["cppcheck"])
