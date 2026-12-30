# Hardware design with KiCad

These rules apply to schematics, boards, libraries and rule files of KiCad. They extend `search.md`.

## How to look

- The section about KiCad in the material describes each changed schematic and board in words: components, connections, copper. It comes from a fixed program, not from the author. The diff leaves these files out. For "line", take the line that stands with the component.
- Connections of a schematic are listed for one sheet. A net can go on through a global label or a sheet pin, and members of a bus are not resolved. Search the other sheets for the name before you call a net incomplete.
- You have no data sheets. A claim about a pin, a limit or a needed part must rest on the pin name and type, a text in the project, or knowledge about this exact part that is beyond doubt. Otherwise leave it out, or name the open condition.
- You see no picture. Do not judge the look of a schematic, the placement, distances or the thermal and radio behaviour of a board, unless a number in the material shows the defect.
- ERC and DRC of KiCad find formal errors better than you. Look for what they cannot know: whether the circuit does what it should.

## Circuit

- **KICAD-01** Follow each changed connection to all of its pins. Did a pin lose its connection, or did two nets become one that must stay apart, such as two supplies or two outputs? A pin without a wire needs a mark for "not connected" or a reason. [KICAD-SCH]
- **KICAD-02** Do labels that should connect have exactly the same text? A local label only connects on its own sheet, a hidden supply pin connects to the net with its name without any wire. [KICAD-SCH]
- **KICAD-03** Does each supply pin of a new or changed component get the supply that the rest of the project gives this part, with the ground that belongs to it? Has a new integrated circuit no capacitor at all between its supply and ground? [ESP-HW] [OWN]
- **KICAD-04** Has an enable, reset, boot or address pin a defined level at power-up, also while the controller that drives it is still in reset? Does the change load such a pin with something that alters the level? [ESP-HW]
- **KICAD-05** Does an open-drain bus, such as I2C, have a pull-up on each line, to a supply that all of its members tolerate, and not a second one on each board without reason? [OWN]
- **KICAD-06** Do both sides of a changed interface fit: transmit to receive, clock to clock, signal levels, and the pin order of a connector compared with its counterpart in the project? [OWN]
- **KICAD-07** Does a changed value still give what the project states or needs? Calculate dividers, filters, current of an LED and feedback of a regulator, and show the calculation in the finding. [OWN]
- **KICAD-08** Does a coil, such as a relay, motor or valve, have a path for its current at switch-off? Is a transistor off while its control pin floats? Are diodes and polarised capacitors the right way round by the nets of their pins? [OWN]

## Schematic, board and parts list

- **KICAD-09** Does the board contain the change of the schematic? Compare components, values, footprints and nets by searching the board file. Report a difference if the pull request presents the board as finished. [KICAD-PCB]
- **KICAD-10** Does the footprint fit the symbol: same number of pads, same numbers, and the package that value or part number name? A changed symbol library must not move a signal to another pad. [KICAD-SCH] [OWN]
- **KICAD-11** Do value, part number, supplier number and data sheet still describe the same part after the change? Is a part marked "do not populate" or left out of the parts list although the circuit needs it? [KICAD-SCH]

## Board

- **KICAD-12** Were tracks or vias of a supply or power net made narrower or fewer, although its load did not fall? Compare with the widths that the net had and with its net class. [KICAD-PCB]
- **KICAD-13** Was the outline of a copper area changed without filling it again, or is an area not filled at all? The production data then show old copper. KiCad can fill again before it plots, so look how the project makes these data. [KICAD-PCB]
- **KICAD-14** Were minimum clearance, width, drill or a rule file loosened, or was a check of ERC or DRC set to "ignore" or a single message excluded? Ask what it hides and whether the reason stands in the pull request. [KICAD-PCB]
- **KICAD-15** Did the outline, mounting holes or connectors move although a housing or a second board in the project depends on them? [OWN]

## Severity here

A board that has to be made again or can destroy a component is High. A part with a wrong value that can be exchanged by hand is Medium. A wrong text in the parts list without a wrong part is Low. Danger from mains voltage, batteries or heat can be Critical. [OWN]
