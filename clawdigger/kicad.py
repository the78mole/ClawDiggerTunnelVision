"""Reads the change of KiCad schematics and boards as components, connections and copper.

A schematic or a board is a text file, but its diff mostly consists of coordinates and random IDs. Nobody
can see in it which pin is connected to what. This module compares the two states of a file and describes the
difference in words, with the lines of the file in which the elements stand.

It only reads the files and needs no KiCad. It does not replace the checks of KiCad (ERC and DRC).

@relation(REV-061, scope=file)
"""

from __future__ import annotations

import math
import re
from collections import Counter, defaultdict
from collections.abc import Callable, Iterator
from dataclasses import dataclass, field, replace
from functools import lru_cache
from pathlib import PurePosixPath
from typing import Any

from clawdigger.analysers import Message, Report
from clawdigger.snapshot import Snapshot

SCHEMATIC, BOARD = ".kicad_sch", ".kicad_pcb"
MAX_FILE = 40_000_000
MAX_ITEMS = 2000  # lines of one kind in one file
MAX_PINS = 40  # of one net
MAX_TEXT = 100
_TOKEN = re.compile(r'[()]|"(?:[^"\\]|\\.)*"|[^\s()"]+|"', re.DOTALL)  # the last one is never closed
_ESCAPE = re.compile(r"\\(.)", re.DOTALL)


class KicadError(Exception):
    """The file cannot be read."""


class Node(list):
    """A list in brackets: the name, then texts and further nodes."""

    __slots__ = ("line",)

    def __init__(self, line: int) -> None:
        super().__init__()
        self.line = line

    @property
    def name(self) -> str:
        return self[0] if self and isinstance(self[0], str) else ""

    @property
    def first(self) -> str:
        """The text that comes directly after the name."""
        return self[1] if len(self) > 1 and isinstance(self[1], str) else ""

    def all(self, *names: str) -> Iterator[Node]:
        return (item for item in self if isinstance(item, Node) and item.name in names)

    def get(self, *names: str) -> Node | None:
        return next(self.all(*names), None)

    def text(self, name: str, default: str = "") -> str:
        """First text after the name of a child."""
        node = self.get(name)
        return next((item for item in node[1:] if isinstance(item, str)), default) if node else default

    def numbers(self, name: str) -> list[float]:
        node = self.get(name)
        found = []
        for item in node[1:] if node else ():
            try:
                number = float(item)
            except (TypeError, ValueError):
                continue
            if math.isfinite(number):
                found.append(number)
        return found

    def on(self, name: str, default: bool = False) -> bool:
        """A flag, written as "(dnp yes)", "(dnp)" or as the word alone."""
        if self.get(name):
            return self.text(name, "yes") in ("yes", "true")
        return name in self[1:] or default


def parse(data: bytes) -> Node:
    """Without recursion, because the nesting comes from the pull request."""
    text = data.decode("utf-8", "replace")
    line, last = 1, 0
    root: Node | None = None
    open_nodes: list[Node] = []
    for match in _TOKEN.finditer(text):
        start = match.start()
        line += text.count("\n", last, start)
        last = start
        token = match[0]
        if token == "(":
            node = Node(line)
            if open_nodes:
                open_nodes[-1].append(node)
            elif root is not None:
                raise KicadError(f"line {line}: text after the end")
            else:
                root = node
            open_nodes.append(node)
        elif token == ")":
            if not open_nodes:
                raise KicadError(f"line {line}: bracket without a beginning")
            open_nodes.pop()
        elif not open_nodes:
            raise KicadError(f"line {line}: not in the format of KiCad 6 or later")
        elif token == '"':
            raise KicadError(f"line {line}: quote without an end")
        elif token[0] == '"':
            open_nodes[-1].append(_ESCAPE.sub(r"\1", token[1:-1]))
        else:
            open_nodes[-1].append(token)
    if open_nodes or root is None:
        raise KicadError(f"line {open_nodes[-1].line if open_nodes else 1}: bracket without an end")
    return root


def _short(text: str) -> str:
    text = " ".join(text.split())
    return text if len(text) <= MAX_TEXT else text[:MAX_TEXT] + "…"


def _frozen(node: Node) -> tuple:
    """For comparing. ``_check_depth`` limits the depth before."""
    return tuple(_frozen(item) if isinstance(item, Node) else item for item in node)


def _check_depth(root: Node) -> None:
    level, depth = [root], 0
    while level := [item for node in level for item in node if isinstance(item, Node)]:
        depth += 1
        if depth > 100:
            raise KicadError(f"line {level[0].line}: nested too deeply")


def _id(node: Node) -> str:
    return node.text("uuid") or node.text("tstamp")


# Elements with a name and properties ----------------------------------------


@dataclass
class Part:
    """A component in a schematic or on a board."""

    line: int
    name: str
    properties: dict[str, str]
    place: tuple


def _properties(node: Node) -> dict[str, str]:
    """All fields. Boards before KiCad 8 keep reference and value as texts of the footprint."""
    found = {item[1]: item[2] for item in node.all("property")
             if len(item) > 2 and isinstance(item[1], str) and isinstance(item[2], str) and not item[1].startswith("ki_")}
    for text in node.all("fp_text"):
        if len(text) > 2 and text[1] in ("reference", "value") and isinstance(text[2], str):
            found.setdefault(text[1].capitalize(), text[2])
    return {key: value for key, value in found.items() if value not in ("", "~")}


def _named(properties: dict[str, str]) -> str:
    return ", ".join(f"{_short(key)} {_short(value)!r}" for key, value in properties.items() if value)


def _compare_parts(old: dict[str, Part], new: dict[str, Part]) -> tuple[list[str], set[str]]:
    """Lines about the parts, and the IDs of those that are new or have other properties."""
    lines, touched, moved = [], set(), []
    for key, part in new.items():
        before = old.get(key)
        if before is None:
            lines.append(f"+ {part.name} (line {part.line}): {_named(part.properties)}")
            touched.add(key)
            continue
        changes = [f"{_short(name)} {_short(before.properties.get(name, ''))!r} -> {_short(part.properties.get(name, ''))!r}"
                   for name in dict.fromkeys((*before.properties, *part.properties))
                   if before.properties.get(name, "") != part.properties.get(name, "")]
        if before.name != part.name:
            changes.insert(0, f"was {before.name}")
        if changes:
            lines.append(f"~ {part.name} (line {part.line}): {'; '.join(changes)}")
            touched.add(key)
        if before.place != part.place:
            moved.append(f"{part.name} (line {part.line})")
    lines += [f"- {part.name}: {_named(part.properties)}" for key, part in old.items() if key not in new]
    lines = _limit(lines, "components")
    if moved:
        lines.append(f"moved or turned: {', '.join(_limit(moved, 'components'))}")
    return lines, touched


_CUT = "are not listed here"


def _limit(lines: list[str], kind: str) -> list[str]:
    if len(lines) <= MAX_ITEMS:
        return lines
    return [*lines[:MAX_ITEMS], f"{len(lines) - MAX_ITEMS} more {kind} {_CUT}"]


# Nets -----------------------------------------------------------------------


@dataclass
class Net:
    names: set[str] = field(default_factory=set)
    #: Fixed ID of a pin, and how it is shown.
    pins: dict[str, str] = field(default_factory=dict)
    closed: bool = False  # has a mark for "not connected"

    @property
    def title(self) -> str:
        return "/".join(sorted(_short(name) for name in self.names)) or "without a name"


def _compare_nets(old: list[Net], new: list[Net], touched: set[str]) -> list[str]:
    """Nets with other pins or names, and those of the touched parts. The ID of a pin begins with that of its part."""
    of_pin = {pin: number for number, net in enumerate(old) for pin in net.pins}
    lines = []
    for net in new:
        if not net.pins:
            continue
        shared = Counter(of_pin[pin] for pin in net.pins if pin in of_pin).most_common(1)
        before = old[shared[0][0]] if shared else None  # the one with the most pins of this net
        came = [shown for pin, shown in net.pins.items() if before is None or pin not in before.pins]
        gone = [shown for pin, shown in before.pins.items() if pin not in net.pins] if before else []
        renamed = before is not None and before.names != net.names
        closed = before is not None and before.closed != net.closed
        if not (came or gone or renamed or closed or any(pin.partition(" ")[0] in touched for pin in net.pins)):
            continue
        pins = list(net.pins.values())
        text = f"{net.title}: {', '.join(pins[:MAX_PINS])}"
        if len(pins) > MAX_PINS:
            text += f" and {len(pins) - MAX_PINS} more"
        if len(pins) == 1 and not net.names:
            text = f"{pins[0]} is connected to nothing" + (", marked as intended" if net.closed else "")
        if before is None:
            text += " [new]"
        else:
            if came:
                text += f" [new here: {', '.join(came[:MAX_PINS])}]"
            if gone:
                text += f" [no longer here: {', '.join(gone[:MAX_PINS])}]"
            if renamed:
                text += f" [was {before.title}]"
            if closed and not net.closed:
                text += " [mark for not connected removed]"
        lines.append(text)
    return _limit(sorted(lines), "nets")


# Schematics -----------------------------------------------------------------

_Point = tuple[int, int]


def _point(x: float, y: float) -> _Point:
    return round(x * 10000), round(y * 10000)


def _place(node: Node) -> _Point:
    x, y = (*node.numbers("at"), 0.0, 0.0)[:2]
    return _point(x, y)


def _on_segment(point: _Point, start: _Point, end: _Point) -> bool:
    (x, y), (x1, y1), (x2, y2) = point, start, end
    return (min(x1, x2) <= x <= max(x1, x2) and min(y1, y2) <= y <= max(y1, y2)
            and (x2 - x1) * (y - y1) == (y2 - y1) * (x - x1))


class _Groups:
    """Points that belong together."""

    def __init__(self) -> None:
        self._parent: dict[_Point, _Point] = {}

    def find(self, point: _Point) -> _Point:
        while (parent := self._parent.setdefault(point, point)) != point:
            self._parent[point] = self._parent[parent]
            point = parent
        return point

    def join(self, one: _Point, other: _Point) -> None:
        self._parent[self.find(one)] = self.find(other)


def _library(root: Node) -> dict[str, Node]:
    symbols = root.get("lib_symbols")
    return {item.first: item for item in symbols.all("symbol") if item.first} if symbols else {}


def _library_pins(symbol: Node, unit: str, style: str) -> Iterator[Node]:
    """Pins of one unit. The names of the parts of a symbol end with unit and style, 0 means all."""
    for part in symbol.all("symbol"):
        found = re.search(r"_(\d+)_(\d+)$", part.first)
        if found and found[1] in ("0", unit) and found[2] in ("0", style):
            yield from part.all("pin")


def _symbol_name(node: Node, properties: dict[str, str]) -> str:
    """The reference, and all of them if the sheet is used several times."""
    found = [item.text("reference") for project in (node.get("instances") or Node(0)).all("project")
             for item in project.all("path")]
    names = sorted({name for name in found if name} or {properties.get("Reference", "?")})
    return "/".join(_short(name) for name in names[:8])


@dataclass
class Sheet:
    parts: dict[str, Part]
    nets: list[Net]
    others: Counter
    pins_of_library: dict[str, dict[str, str]]


def _pin_place(node: Node, pin: Node) -> _Point:
    x, y, turn = (*node.numbers("at"), 0.0, 0.0, 0.0)[:3]
    px, py = (*pin.numbers("at"), 0.0, 0.0)[:2]
    # The library counts upwards, the sheet downwards. Only quarter turns are possible.
    px, py = {0: (px, py), 90: (-py, px), 180: (-px, -py), 270: (py, -px)}.get(round(turn) % 360, (px, py))
    mirror = node.text("mirror")
    if mirror == "x":
        py = -py
    elif mirror == "y":
        px = -px
    return _point(x + px, y - py)


def _wires(root: Node, groups: _Groups) -> list[tuple[_Point, _Point]]:
    wires = []
    for wire in root.all("wire"):
        points = [_point(*item) for item in _points(wire)]
        for start, end in zip(points, points[1:], strict=False):
            wires.append((start, end))
            groups.join(start, end)
    return wires


def _points(node: Node) -> list[tuple[float, float]]:
    found = []
    for item in (node.get("pts") or Node(0)).all("xy"):
        try:
            found.append((float(item[1]), float(item[2])))
        except (IndexError, TypeError, ValueError) as error:
            raise KicadError(f"line {item.line}: not a point") from error
    return found


_LABELS = ("label", "global_label", "hierarchical_label")


def _sheet(root: Node) -> Sheet:
    groups = _Groups()
    wires = _wires(root, groups)

    def attach(point: _Point) -> None:
        for start, end in wires:
            if _on_segment(point, start, end):
                groups.join(point, start)

    for node in root.all("junction", *_LABELS):
        attach(_place(node))

    nets: dict[_Point, Net] = defaultdict(Net)
    # A label, a global label and a power symbol with the same text are one net on a sheet.
    names: dict[str, list[_Point]] = defaultdict(list)
    for node in root.all(*_LABELS):
        if node.first:
            names[node.first].append(_place(node))
    parts, pins, library = {}, [], _library(root)
    for number, node in enumerate(root.all("symbol")):
        properties = _properties(node)
        symbol = library.get(node.text("lib_name") or node.text("lib_id"))
        key = _id(node) or f"symbol {number}"
        reference = _symbol_name(node, properties)
        unit, style = node.text("unit", "1"), node.text("body_style") or node.text("convert", "1")
        # Power symbols name a net. In old libraries only their reference tells what they are.
        power = symbol is not None and (symbol.get("power") is not None or reference.startswith("#"))
        if not power:
            properties.pop("Reference", None)
            properties = {"Symbol": node.text("lib_id"), **properties}
            for flag, default, text in (("in_bom", True, "in the BOM"), ("on_board", True, "on the board"),
                                        ("dnp", False, "do not populate")):
                if (state := node.on(flag, default)) != default:
                    properties[text] = "yes" if state else "no"
            shown = reference + (f" unit {unit}" if unit != "1" else "")
            parts[key] = Part(node.line, shown, properties, _frozen(node.get("at") or Node(0)) + (node.text("mirror"),))
        for pin in _library_pins(symbol, unit, style) if symbol is not None else ():
            place, called = _pin_place(node, pin), pin.text("name")
            kind = pin.first
            if power:
                if kind == "power_in":  # PWR_FLAG has an output and names nothing
                    names[properties.get("Value", called)].append(place)
                continue
            if kind == "power_in" and pin.on("hide"):
                names[called].append(place)
            what = ", ".join(_short(word) for word in (called, kind) if word not in ("", "~", "passive"))
            pins.append((place, f"{key} {pin.text('number')}",
                         f"{reference}.{pin.text('number')}" + (f" ({what})" if what else "")))
    for sheet in root.all("sheet"):
        title = _properties(sheet)
        shown = title.get("Sheetname") or title.get("Sheet name") or "?"
        for pin in sheet.all("pin"):
            if pin.first:
                pins.append((_place(pin), f"{_id(sheet)} {pin.first}", f"sheet {_short(shown)}.{_short(pin.first)}"))
    for places in names.values():
        for place in places[1:]:
            groups.join(places[0], place)
    for text, places in names.items():
        nets[groups.find(places[0])].names.add(text)
    for place, key, shown in pins:
        nets[groups.find(place)].pins[key] = shown
    for node in root.all("no_connect"):
        nets[groups.find(_place(node))].closed = True
    others = Counter()
    for node in root.all("text", "text_box", "sheet", "title_block", "bus", "bus_alias"):
        others[node.name, _frozen(node)] += 1
    symbols = {title: {pin.text("number"): f"{pin.text('name')} ({pin.first})"
                       for part in symbol.all("symbol") for pin in part.all("pin")}
               for title, symbol in library.items()}
    return Sheet(parts, list(nets.values()), others, symbols)


def _compare_schematics(before: Sheet, after: Sheet) -> list[str]:
    parts, touched = _compare_parts(before.parts, after.parts)
    lines = _section("components", parts)
    lines += _section("connections on this sheet, found from wires and labels", _compare_nets(before.nets, after.nets, touched))
    pins = []
    for name, now in after.pins_of_library.items():
        then = before.pins_of_library.get(name, now)
        pins += [f"{_short(name)} pin {number}: {then.get(number, 'missing')} -> {now.get(number, 'missing')}"
                 for number in dict.fromkeys((*then, *now)) if then.get(number) != now.get(number)]
    lines += _section("pins of the symbols in this file", _limit(pins, "pins"))
    lines += _section("other elements", _compare_others(before.others, after.others))
    return lines


def _compare_others(old: Counter, new: Counter) -> list[str]:
    lines = []
    for sign, found in (("+", new - old), ("-", old - new)):
        for (kind, frozen), _count in found.items():
            lines.append(f"{sign} {kind}: {_short(_words(frozen))}")
    return _limit(lines, "elements")


def _words(frozen: tuple) -> str:
    """Texts of an element, without its place and look."""
    if frozen and frozen[0] in ("at", "effects", "uuid", "tstamp", "stroke", "fill", "size", "pts", "instances", "xy"):
        return ""
    return " ".join(filter(None, (_words(item) if isinstance(item, tuple) else item for item in frozen[1:])))


def _section(title: str, lines: list[str]) -> list[str]:
    return [f"{title}:", *(f"  {line}" for line in lines)] if lines else []


# Boards ---------------------------------------------------------------------


@dataclass
class Copper:
    """Tracks and vias of one net."""

    widths: Counter = field(default_factory=Counter)  # width and layer, with the length
    vias: Counter = field(default_factory=Counter)
    places: Counter = field(default_factory=Counter)

    def __str__(self) -> str:
        tracks = [f"{length:.1f} mm of {width} mm on {_short(layer)}" for (width, layer), length in sorted(self.widths.items())]
        vias = [f"{count} vias {size}/{drill}" for (size, drill), count in sorted(self.vias.items())]
        return ", ".join(tracks + vias) or "no tracks"


@dataclass
class Inside:
    pads: dict[str, Counter]
    drawings: Counter


@dataclass
class Board:
    version: str
    parts: dict[str, Part]
    #: Pads and drawings of every footprint.
    insides: dict[str, Inside]
    nets: list[Net]
    copper: dict[str, Copper]
    zones: dict[str, Part]
    fills: dict[str, tuple]
    outline: tuple[Counter, str]
    others: Counter
    counts: Counter


def _shape(node: Node, *names: str) -> tuple:
    """These children of the node in the given order, with numbers that do not depend on how they are written."""
    def plain(item: object) -> object:
        if isinstance(item, Node):
            return tuple(plain(part) for part in item)
        try:
            return f"{float(str(item)):g}"
        except ValueError:
            return item

    return tuple(plain(item) for item in sorted(node.all(*names), key=lambda item: names.index(item.name)))


_PAD = ("size", "drill", "layers", "rect_delta", "roundrect_rratio", "chamfer_ratio", "chamfer", "clearance", "zone_connect",
        "solder_mask_margin", "solder_paste_margin", "solder_paste_margin_ratio", "options", "primitives")
_DRAWINGS = ("fp_line", "fp_rect", "fp_circle", "fp_arc", "fp_poly", "fp_curve")


def _inside(node: Node) -> Inside:
    """Pads and drawings, with their places in the footprint, so that moving the footprint changes nothing."""
    turn = (*node.numbers("at"), 0.0, 0.0, 0.0)[2]
    pads: dict[str, Counter] = defaultdict(Counter)
    for pad in node.all("pad"):
        x, y, angle = (*pad.numbers("at"), 0.0, 0.0, 0.0)[:3]  # the angle contains that of the footprint
        what = " ".join(item for item in pad[2:4] if isinstance(item, str))
        place = f"at {x:g} {y:g}, turned by {(angle - turn) % 360:g}"
        pads[pad.first or "without a number"][(what, place, *_shape(pad, *_PAD))] += 1
    drawings = Counter(
        (item.name, *_shape(item, "start", "mid", "end", "center", "pts", "layer", "width", "stroke", "fill"))
        for item in node.all(*_DRAWINGS))
    return Inside(pads, drawings)


def _compare_insides(before: Board, after: Board) -> list[str]:
    lines = []
    # Another version of KiCad writes the same drawing in another way.
    same_format = before.version == after.version
    if before.insides and not same_format:
        lines.append("not compared because of the other version of the file format: drawings inside the footprints, "
                     "such as courtyards, cut-outs and silkscreen")
    for key, now in after.insides.items():
        then, part = before.insides.get(key), after.parts[key]
        if then is None:
            continue
        if before.parts[key].properties.get("side") != part.properties.get("side"):
            continue  # everything is mirrored, and the change of the side is already listed
        for name in dict.fromkeys((*then.pads, *now.pads)):
            old, new = then.pads.get(name, Counter()), now.pads.get(name, Counter())
            if old != new:
                lines.append(f"{part.name} (line {part.line}) pad {_short(name)}: {_pads(old - new, new - old)}")
        if same_format and then.drawings != now.drawings:
            layers = {item[1] for shape in (then.drawings - now.drawings) + (now.drawings - then.drawings)
                      for item in shape[1:] if item[0] == "layer" and len(item) > 1}
            lines.append(f"{part.name} (line {part.line}): other drawings on {_short(', '.join(sorted(map(str, layers))))}")
    return _limit(lines, "footprints")


def _pads(old: Counter, new: Counter) -> str:
    """The pads with one number that differ. Of a single one only what differs, so that nothing hides it."""
    def text(item: object) -> str:
        return f"({' '.join(map(text, item))})" if isinstance(item, tuple) else str(item)

    def listed(pads: list[list[str]]) -> str:
        more = f"; and {len(pads) - 10} more" if len(pads) > 10 else ""
        return ("; ".join(" ".join(map(_short, pad)) or "nothing" for pad in pads[:10]) or "none") + more

    then, now = ([[text(item) for item in pad] for pad in found.elements()] for found in (old, new))
    if len(then) == len(now) == 1:
        then, now = [[item for item in then[0] if item not in now[0]]], [[item for item in now[0] if item not in then[0]]]
    one, other = listed(then), listed(now)
    return f"{one} -> {other}" if one != other else f"{one} -> other values, too long to show"


def _board(root: Node) -> Board:
    numbers = {node[1]: node[2] for node in root.all("net")
               if len(node) > 2 and isinstance(node[1], str) and isinstance(node[2], str)}

    def net_of(node: Node) -> str:
        """Until KiCad 9 a number, with the name only at pads. Later the name."""
        found = node.get("net")
        last = found[-1] if found is not None and len(found) > 1 and isinstance(found[-1], str) else ""
        return numbers.get(last, last) if found is not None and len(found) == 2 else last

    parts: dict[str, Part] = {}
    insides: dict[str, Inside] = {}
    nets: dict[str, Net] = {}
    for number, node in enumerate(root.all("footprint", "module")):
        properties = _properties(node)
        key = _id(node) or f"footprint {number}"
        reference = _short(properties.pop("Reference", "?"))
        attributes = " ".join(sorted(item for item in (node.get("attr") or Node(0))[1:] if isinstance(item, str)))
        properties = {**properties, "Footprint": node.first, "side": node.text("layer"), "attributes": attributes}
        for skip in ("Sheetfile", "Sheetname"):
            properties.pop(skip, None)
        parts[key] = Part(node.line, reference, {k: v for k, v in properties.items() if v}, _frozen(node.get("at") or Node(0)))
        insides[key] = _inside(node)
        for pad in node.all("pad"):
            called = pad.first
            if not called:  # holes for screws and paste
                continue
            name = net_of(pad)
            what = ", ".join(_short(word) for word in (pad.text("pinfunction"), pad.text("pintype")) if word not in ("", "~", "passive"))
            title = name or f"{key} {called}"
            net = nets.setdefault(title, Net({name} if name else set()))
            net.pins[f"{key} {called}"] = f"{reference}.{_short(called)}" + (f" ({what})" if what else "")
            net.closed = net.closed or "no_connect" in pad.text("pintype")

    copper: dict[str, Copper] = defaultdict(Copper)
    for node in root.all("segment", "arc"):
        start, end = node.numbers("start"), node.numbers("end")
        if len(start) == len(end) == 2:
            copper[net_of(node)].widths[node.text("width"), node.text("layer")] += math.dist(start, end)
            copper[net_of(node)].places[_shape(node, "start", "mid", "end", "width", "layer")] += 1
    for node in root.all("via"):
        copper[net_of(node)].vias[node.text("size"), node.text("drill")] += 1
        copper[net_of(node)].places[_shape(node, "at", "size", "drill", "layers")] += 1

    zones, fills = {}, {}
    for number, node in enumerate(root.all("zone")):
        key = _id(node) or f"zone {number}"
        area = node.get("keepout")
        layers = " ".join(item for item in (node.get("layers") or node.get("layer") or Node(0))[1:] if isinstance(item, str))
        pads, fill = node.get("connect_pads"), node.get("fill")
        properties = {
            "layers": layers, "name": node.text("name"), "priority": node.text("priority"),
            "min. thickness": node.text("min_thickness"), "pads": _plain(pads), "fill": _plain(fill),
            "keep-out": _plain(area)}
        title = "keep-out area" if area else f"zone {_short(node.text('net_name') or net_of(node) or 'without a net')}"
        zones[key] = Part(node.line, title, {k: v for k, v in properties.items() if v},
                          tuple(_frozen(item) for item in node.all("polygon")))
        if not area:
            fills[key] = tuple(_frozen(item) for item in node.all("filled_polygon", "fill_segments"))

    edges, box = Counter(), []
    others, counts = Counter(), Counter()
    for node in root:
        if not isinstance(node, Node):
            continue
        if node.name.startswith("gr_") and node.text("layer") == "Edge.Cuts":
            edges[tuple(item for item in _frozen(node) if not (isinstance(item, tuple) and item[:1] in (("uuid",), ("tstamp",))))] += 1
            box += [node.numbers(name) for name in ("start", "mid", "end")] + [list(item) for item in _points(node)]
        elif node.name in ("gr_text", "title_block", "layers", "setup", "general", "net_class", "dimension"):
            for item in node if node.name in ("setup", "general", "layers", "title_block") else [node]:
                if isinstance(item, Node):
                    others[node.name, _frozen(item)] += 1
        elif node.name not in ("net", "footprint", "module", "segment", "arc", "via", "zone", "version", "generator",
                               "generator_version", "paper", "embedded_fonts"):
            counts[node.name, _frozen(node)] += 1
    box = [point for point in box if len(point) == 2]
    size = ""
    if box:
        (left, right), (top, bottom) = ((min(axis), max(axis)) for axis in zip(*box, strict=True))
        size = f"about {right - left:.1f} x {bottom - top:.1f} mm"
    return Board(root.text("version"), parts, insides, list(nets.values()), copper, zones, fills, (edges, size), others, counts)


def _plain(node: Node | None) -> str:
    """The node in one line, as in the file."""
    if node is None:
        return ""

    def text(item: list) -> str:
        return " ".join(f"({text(part)})" if isinstance(part, Node) else part for part in item)

    return _short(text(node[1:]) or "yes")


def _compare_boards(before: Board, after: Board) -> list[str]:
    parts, touched = _compare_parts(before.parts, after.parts)
    lines = _section("components", parts)
    lines += _section("pads and drawings inside the footprints", _compare_insides(before, after))
    lines += _section("connections of the pads", _compare_nets(before.nets, after.nets, touched))
    tracks = []
    for name in sorted({*before.copper, *after.copper}):
        old, new = before.copper.get(name, Copper()), after.copper.get(name, Copper())
        if str(old) != str(new):
            tracks.append(f"{_short(name) or 'without a net'}: {old} -> {new}")
        elif old.places != new.places:
            tracks.append(f"{_short(name) or 'without a net'}: other places, but still {new}")
    lines += _section("tracks and vias by net", _limit(tracks, "nets"))
    zones, _touched = _compare_parts(before.zones, after.zones)
    for key, fill in after.fills.items():
        zone, then = after.zones[key], before.zones.get(key)
        if not fill:
            zones.append(f"{zone.name} (line {zone.line}): not filled in this file")
        elif then and then.place != zone.place and before.fills.get(key) == fill:
            zones.append(f"{zone.name} (line {zone.line}): other outline, but the same filled copper as before")
    lines += _section("copper areas and keep-out areas", _limit(zones, "areas"))
    if before.outline[0] != after.outline[0]:
        lines.append(f"outline of the board changed: {before.outline[1] or 'none'} -> {after.outline[1] or 'none'}")
    lines += _section("settings and texts of the board", _compare_others(before.others, after.others))
    kinds = Counter()
    for (kind, _frozen_node), count in ((before.counts - after.counts) + (after.counts - before.counts)).items():
        kinds[kind] += count
    if kinds:
        lines.append("also changed: " + ", ".join(f"{count} {_short(kind)}" for kind, count in sorted(kinds.items())))
    return lines


# The change -----------------------------------------------------------------


@dataclass(frozen=True)
class Change:
    """The change of a pull request with KiCad files."""

    #: Without the files that are described in ``lines``.
    snapshot: Snapshot
    #: All changed files, also those.
    touched_files: tuple[str, ...]
    lines: tuple[str, ...] = ()
    report: Report | None = None

    @property
    def size(self) -> int:
        """Lines to read, for the estimate of the cost."""
        return sum(len(numbers) for numbers in self.snapshot.changed_lines.values()) + len(self.lines)


_KINDS: dict[str, tuple[str, Callable, Callable]] = {
    SCHEMATIC: ("schematic", _sheet, _compare_schematics), BOARD: ("board", _board, _compare_boards)}


def is_described(path: str) -> bool:
    """Whether the model gets a file with this name in words."""
    return PurePosixPath(path).suffix in _KINDS


def _read(path: str, data: bytes) -> tuple[str, Any]:
    """Version of the format, and the content. Raises ``KicadError``, whatever is in the file."""
    if len(data) > MAX_FILE:
        raise KicadError("the file is too large")
    root = parse(data)
    _check_depth(root)
    if root.name != path.rpartition(".")[2]:
        raise KicadError("line 1: not in the format of KiCad 6 or later")
    try:
        return root.text("version"), _KINDS[PurePosixPath(path).suffix][1](root)
    except (ValueError, TypeError, IndexError, AttributeError, ArithmeticError) as error:
        raise KicadError("unexpected content") from error


def _describe(path: str, old: bytes | None, new: bytes, earlier: str) -> list[str]:
    """``earlier`` is the path of the old state."""
    kind, read_root, compare = _KINDS[PurePosixPath(path).suffix]
    version, after = _read(path, new)
    then, before = version, read_root(Node(1))
    hint, lines = "", []
    if old is None:
        hint = " (new file)"
    else:
        try:
            then, before = _read(earlier, old)
        except KicadError as error:
            hint = f" (the earlier state is not readable, {error}, so everything counts as new)"
    if earlier != path:
        hint += f" (was {earlier})"
    if then != version:
        lines.append(f"version of the file format: {_short(then)} -> {_short(version)}")
    lines += compare(before, after)
    return [f"{kind} {path}{hint}:", *(f"  {line}" for line in lines or [
        "no difference in what this program compares, for example only another order or look of the elements"])]


# The estimate, the review and the guide ask for the same change.
@lru_cache(maxsize=4)
def read(snapshot: Snapshot) -> Change:
    """Describes the changed schematics and boards. What it cannot read stays in the diff."""
    lines, done, messages = [], [], []
    paths = [path for path in snapshot.touched_files if is_described(path)]
    renamed = {new: old for new, old in snapshot.renamed_files.items()
               if new in paths and PurePosixPath(old).suffix == PurePosixPath(new).suffix} if paths else {}
    new_names = {old: new for new, old in renamed.items()}
    for path in paths:
        entry = snapshot.tree.get(path)
        if entry and not entry.regular:
            continue
        if entry is None:
            what = f"renamed to {new_names[path]}" if path in new_names else "deleted"
            lines.append(f"{_KINDS[PurePosixPath(path).suffix][0]} {path}: {what}")
            done.append(path)
            continue
        earlier = renamed.get(path, path)
        try:
            lines += _describe(path, snapshot.start_content(earlier), snapshot.content(path), earlier)
        except KicadError as error:
            line = re.match(r"line (\d+): ", str(error))
            messages.append(Message("kicad", path, int(line[1]) if line else 1, "unreadable", str(error)))
        else:
            done.append(path)
    if not paths:
        return Change(snapshot, tuple(snapshot.touched_files))
    state = "ran"
    if messages:
        state = f"failed: {len(messages)} of {len(paths)} files not readable"
    elif any(line.endswith(_CUT) for line in lines):
        state = f"failed: more than {MAX_ITEMS} elements of a kind in one file, the rest is not described"
    hidden = tuple(re.sub(r"([\\*?\[\]])", r"\\\1", path) for path in done)
    return Change(replace(snapshot, ignore=(*snapshot.ignore, *hidden)), tuple(snapshot.touched_files), tuple(lines),
                  Report("kicad", len(paths), state, messages))
