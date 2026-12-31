"""Tests for the description of changed schematics and boards.

The rules for connections were compared with the netlists that KiCad 7 exports for its own example projects.
"""

from __future__ import annotations

from pathlib import Path

import pytest
from test_review import FakeProvider, change, commit, repo  # noqa: F401

from clawdigger import guide, kicad
from clawdigger.review import review
from clawdigger.settings import ReviewSettings
from clawdigger.snapshot import Snapshot

PIN = '(pin {kind} line (at {at}) (length 1) (name "{name}") (number "{number}"))'
LIBRARY = "(lib_symbols {})".format(" ".join([
    '(symbol "D:R" (symbol "R_1_1" {} {}))'.format(
        PIN.format(kind="passive", at="0 2 270", name="~", number=1),
        PIN.format(kind="passive", at="0 -2 90", name="~", number=2)),
    '(symbol "P:GND" (power) (symbol "GND_1_1" {}))'.format(PIN.format(kind="power_in", at="0 0 0", name="GND", number=1)),
    '(symbol "P:FLAG" (power) (symbol "FLAG_1_1" {}))'.format(PIN.format(kind="power_out", at="0 0 0", name="", number=1)),
]))


def symbol(kind: str, name: str, value: str, at: str, more: str = "") -> str:
    return (f'(symbol (lib_id "{kind}") (at {at}) (unit 1) {more} (uuid {name})\n'
            f' (property "Reference" "{name}" (at 0 0 0)) (property "Value" "{value}" (at 0 0 0)))')


def wire(*points: str) -> str:
    return f"(wire (pts {' '.join(f'(xy {point})' for point in points)}))"


def schematic(*items: str) -> str:
    return "\n".join(["(kicad_sch (version 20231120)", LIBRARY, *items, ")\n"])


# R1.1 at (10, 8), R1.2 at (10, 12). R2 is turned: its pins are at (18, 12) and (22, 12).
R1, R2 = symbol("D:R", "R1", "10k", "10 10 0"), symbol("D:R", "R2", "1k", "20 12 90")
GROUND = symbol("P:GND", "#PWR1", "GND", "22 12 0")
JOIN = wire("10 12", "18 12")


def lines(repo: Path, old: str | None, new: str, name: str = "a.kicad_sch") -> str:  # noqa: F811
    if old is not None:
        commit(repo, {name: old})
    return "\n".join(kicad.read(change(repo, {name: new})).lines)


def test_value_and_connections_of_a_component(repo: Path) -> None:  # noqa: F811
    """@relation(REV-061, scope=function)"""
    text = lines(repo, schematic(R1, R2, GROUND, JOIN), schematic(R1.replace("10k", "1M"), R2, GROUND, JOIN))
    assert "~ R1 (line 3): Value '10k' -> '1M'" in text
    assert "without a name: R1.2, R2." in text
    assert "GND" not in text  # The other end of R2 did not change.


def test_removed_wire(repo: Path) -> None:  # noqa: F811
    text = lines(repo, schematic(R1, R2, GROUND, JOIN), schematic(R1, R2, GROUND))
    assert "R1.2 is connected to nothing [no longer here: R2." in text


def test_labels_flags_and_crossing_wires(repo: Path) -> None:  # noqa: F811
    label = '(label "NET" (at {}))'
    flag = symbol("P:FLAG", "#FLG1", "PWR_FLAG", "10 8 0")
    other_flag = symbol("P:FLAG", "#FLG2", "PWR_FLAG", "22 12 0")
    # The label lies in the middle of one wire. The second wire crosses it without a junction.
    items = [R1, R2, GROUND, flag, other_flag, wire("10 12", "10 16"), wire("8 14", "12 14"), label.format("10 15")]
    text = lines(repo, None, schematic(*items))
    assert "  NET: R1.2 [new]" in text
    assert "  GND: R2." in text
    assert "R1.1 is connected to nothing [new]" in text  # The flags do not connect their nets.
    text = lines(repo, None, schematic(*items, label.format("18 12")))
    assert "  NET: R1.2, R2." in text


def test_moved_components_and_marks(repo: Path) -> None:  # noqa: F811
    text = lines(repo, schematic(R1, "(no_connect (at 10 8))"), schematic(R1.replace("(unit 1)", "(unit 1) (dnp yes)")))
    assert "do not populate '' -> 'yes'" in text
    assert "R1.1 is connected to nothing [mark for not connected removed]" in text


def footprint(name: str, nets: str, x: int = 0) -> str:
    pads = " ".join(f'(pad "{number}" smd rect (at 0 0) {net})' for number, net in enumerate(nets.split(","), 1))
    return (f'(footprint "R_0603" (layer "F.Cu") (uuid {name}) (at {x} 0)\n'
            f' (property "Reference" "{name}") (property "Value" "1k") {pads})')


def zone(right: int, filled: bool = True) -> str:
    fill = '(filled_polygon (layer "F.Cu") (pts (xy 0 0) (xy 5 0) (xy 5 5)))' if filled else ""
    return (f'(zone (net 1) (net_name "GND") (layer "F.Cu") (uuid z1) (polygon (pts (xy 0 0) (xy {right} 0) (xy 5 5))) {fill})')


def board(*items: str) -> str:
    return "\n".join(['(kicad_pcb (version 20240108)', '(net 1 "GND") (net 2 "SDA")', *items, ")\n"])


TRACK = '(segment (start 0 0) (end 3 4) (width {}) (layer "F.Cu") (net {}))'


def test_board(repo: Path) -> None:  # noqa: F811
    """@relation(REV-061, scope=function)"""
    old = board(footprint("R1", '(net 1 "GND"),(net 2 "SDA")'), footprint("R2", '(net 2 "SDA")'), TRACK.format(0.5, 1), zone(5))
    new = board(footprint("R1", '(net 1 "GND"),(net 2 "SDA")', 7), footprint("R2", '(net 1 "GND")'), TRACK.format(0.2, 1),
                zone(9), '(gr_line (start 0 0) (end 30 20) (layer "Edge.Cuts"))')
    text = lines(repo, old, new, "a.kicad_pcb")
    assert "moved or turned: R1 (line 3)" in text
    assert "GND: R1.1, R2.1 [new here: R2.1]" in text and "SDA: R1.2 [no longer here: R2.1]" in text
    assert "GND: 5.0 mm of 0.5 mm on F.Cu -> 5.0 mm of 0.2 mm on F.Cu" in text
    assert "zone GND (line 8): other outline, but the same filled copper as before" in text
    assert "outline of the board changed: none -> about 30.0 x 20.0 mm" in text
    assert "not filled in this file" in lines(repo, None, board(zone(5, filled=False)), "b.kicad_pcb")


def test_nets_with_names_only(repo: Path) -> None:  # noqa: F811
    """KiCad 10 writes no numbers of nets."""
    text = lines(repo, None, board(footprint("R1", '(net "SDA")'), TRACK.format(0.2, '"SDA"')), "a.kicad_pcb")
    assert "SDA: R1.1 [new]" in text and "SDA: no tracks -> 5.0 mm" in text


def test_list_instead_of_the_name_of_a_net(repo: Path) -> None:  # noqa: F811
    """Found by fuzz/clawdigger_fuzz.py."""
    text = lines(repo, None, '(kicad_pcb (net 1 (net "SDA")) (zone (net 1) (layer "F.Cu")))', "a.kicad_pcb")
    assert "zone 1 (line 1)" in text


@pytest.mark.parametrize(("text", "error"), [
    ("(kicad_sch (wire", "line 1: bracket without an end"),
    ("EESchema Schematic File Version 4\n", "line 1: not in the format"),
    ("(kicad_sch\n" + "(a " * 2000 + ")" * 2001, "line 2: nested too deeply"),
    ("(kicad_sch (wire (pts (xy a b))))", "line 1: not a point"),
    ("(kicad_sch (wire (pts (xy 1e999 0) (xy 1 0))))", "unexpected content"),
    ("(kicad_sch\n(text \"" + '\\"' * 200_000, "line 2: quote without an end"),
    ("(kicad_sch (property (a) (b)))\n(x)", "line 2: text after the end"),
])
def test_unreadable_file_stays_in_the_diff(repo: Path, text: str, error: str) -> None:  # noqa: F811
    found = kicad.read(change(repo, {"a.kicad_sch": text, "b[1].kicad_sch": schematic(R1), "b1.txt": "x\n"}))
    assert found.report and found.report.state == "failed: 1 of 2 files not readable"
    assert error in found.report.messages[0].text
    assert found.snapshot.touched_files == ["a.kicad_sch", "b1.txt"]
    assert found.touched_files == ("a.kicad_sch", "b1.txt", "b[1].kicad_sch")


def test_review_and_guide_get_the_description(repo: Path) -> None:  # noqa: F811
    """@relation(REV-060, REV-061, scope=function)"""
    snapshot = change(repo, {"a.kicad_sch": schematic(R1)})
    for rules, described in (((), False), (("kicad",), True)):
        provider = FakeProvider(*[{"findings": []}] * 2)
        result = review(snapshot, provider, "", ReviewSettings(clean_code=False, rules=rules), lambda _: [])
        system, material = provider.prompts[0][:2]
        assert ("KICAD-01" in system, "+ R1 (line 3)" in material, "(lib_symbols" in material) == (
            described, described, not described)
        assert [report.tool for report in result.reports] == (["kicad"] if described else [])
    provider = FakeProvider({"summary": "s", "parts": [{"title": "t", "text": "x", "files": ["a.kicad_sch"]}]})
    found = guide.ask(provider, kicad.read(snapshot), "", "English", "m")
    assert "+ R1 (line 3)" in provider.prompts[0][1] and found["parts"][0]["files"] == ["a.kicad_sch"]


def test_push_is_compared_with_the_earlier_review(repo: Path) -> None:  # noqa: F811
    first = change(repo, {"a.kicad_sch": schematic(R1)})
    second = commit(repo, {"a.kicad_sch": schematic(R1, R2)})
    text = "\n".join(kicad.read(Snapshot.open(repo, first.base, second, since=first.head)).lines)
    assert "+ R2" in text and "+ R1" not in text


def test_pads_and_tracks_with_other_places(repo: Path) -> None:  # noqa: F811
    def lay(turn: int, angle: int, size: str = "1 1", y: int = 0, line: int = 4) -> str:
        return board(f'(footprint "L:R" (layer "F.Cu") (uuid f1) (at 5 5 {turn}) (property "Reference" "R1")\n'
                     f' (fp_line (start 0 0) (end {line} 0) (layer "F.CrtYd") (uuid x{turn}))\n'
                     f' (pad "1" smd rect (at 1.0 0 {angle}) (size {size}) (layers "F.Cu") (net 1 "GND")))',
                     f'(segment (start 0 {y}) (end 3 {y}) (width 0.5) (layer "F.Cu") (net 1))')

    text = lines(repo, lay(0, 0), lay(90, 90), "a.kicad_pcb")
    assert "moved or turned: R1" in text and "pad" not in text and "drawings" not in text and "places" not in text
    text = lines(repo, lay(0, 0), lay(0, 0, "1 2", 7, 6), "b.kicad_pcb")
    assert "R1 (line 3) pad 1: (size 1 1) -> (size 1 2)" in text
    assert "GND: other places, but still 3.0 mm of 0.5 mm on F.Cu" in text
    assert "R1 (line 3): other drawings on F.CrtYd" in text


def test_changed_pads_always_look_different(repo: Path) -> None:  # noqa: F811
    def lay(ratio: str, points: int = 1, copies: int = 1, version: str = "1") -> str:
        shape = " ".join(f"(xy {number} 0)" for number in range(points))
        pad = (f'(pad "1" smd roundrect (at 1 0) (size 1.25 1.75) (layers "F.Cu" "F.Paste" "F.Mask") (roundrect_rratio {ratio})'
               f' (solder_mask_margin 0.05) (primitives (gr_poly (pts {shape}))))')
        return (f'(kicad_pcb (version {version}) (footprint "L:R" (layer "F.Cu") (uuid f1) (at 5 5)'
                f' (property "Reference" "R1") {pad * copies}))')

    assert "pad 1: (roundrect_rratio 0.2) -> (roundrect_rratio 0.25)" in lines(repo, lay("0.2"), lay("0.25"), "a.kicad_pcb")
    assert "-> other values, too long to show" in lines(repo, lay("0.2", 90), lay("0.2", 91), "b.kicad_pcb")
    margin, ratio = "(solder_mask_margin 0.05)", "(roundrect_rratio 0.2)"
    other_order = lay("0.2").replace(f"{ratio} {margin}", f"{margin} {ratio}")
    assert other_order != lay("0.2") and "no difference" in lines(repo, lay("0.2"), other_order, "d.kicad_pcb")
    text = lines(repo, lay("0.2", 1, 12), lay("0.25", 1, 12, "2"), "c.kicad_pcb")
    assert text.count("roundrect_rratio 0.25") == 10 and "and 2 more" in text
    assert "not compared because of the other version of the file format" in text


def test_long_lists(repo: Path, monkeypatch: pytest.MonkeyPatch) -> None:  # noqa: F811
    many = schematic(*[symbol("D:R", f"R{number}", "1k", f"{number * 10} 0 0") for number in range(300)])
    snapshot = change(repo, {"a.kicad_sch": many})
    found = kicad.read(snapshot)
    assert found.report and found.report.state == "ran"
    assert sum("+ R" in line for line in found.lines) == 300
    monkeypatch.setattr(kicad, "MAX_ITEMS", 100)
    kicad.read.cache_clear()
    found = kicad.read(snapshot)
    assert found.report and found.report.state.startswith("failed: more than 100 elements")


def test_renamed_file(repo: Path) -> None:  # noqa: F811
    commit(repo, {"a.kicad_sch": schematic(R1, R2, GROUND, JOIN)})
    (repo / "a.kicad_sch").unlink()
    text = "\n".join(kicad.read(change(repo, {"b.kicad_sch": schematic(R1.replace("10k", "1M"), R2, GROUND, JOIN)})).lines)
    assert "schematic a.kicad_sch: renamed to b.kicad_sch" in text
    assert "schematic b.kicad_sch (was a.kicad_sch):" in text
    assert "~ R1 (line 3): Value '10k' -> '1M'" in text and "R2 (line" not in text


def test_repaired_file(repo: Path) -> None:  # noqa: F811
    commit(repo, {"a.kicad_sch": "(kicad_sch\n(wire"})
    found = kicad.read(change(repo, {"a.kicad_sch": schematic(R1)}))
    assert found.report and (found.report.state, found.report.messages) == ("ran", [])
    assert "earlier state is not readable, line 2: bracket without an end" in found.lines[0]
    assert any("+ R1" in line for line in found.lines)
