# Hardware description in VHDL

These rules apply to VHDL files and the constraint files that belong to them. They extend `search.md`.

## How to look

- First find out for each file whether it is meant for synthesis or only for simulation, such as a test bench or a model. Delays, `wait for`, `after`, files and `real` are normal in simulation.
- List the clocks and resets of the changed entity and which signals belong to which clock. Read the instantiation too, because ports and generics are connected there.
- The project decides on the version of the language, active level and kind of reset, and naming. Do not object to them.
- The analyser only reads the syntax. It finds no missing packages and no wrong types.

## Clocks and resets

- **VHDL-01** Does a signal from another clock or from outside go into logic without synchronising registers? Is a vector synchronised bit by bit, although its bits must arrive together? It then needs a handshake, an asynchronous FIFO or a Gray code. [OPEN-LOGIC-CC] [OPEN-LOGIC-BITS]
- **VHDL-02** Is there combinational logic between the last register of the one clock and the synchroniser of the other? A short false value can then be taken over. [OPEN-LOGIC-BITS]
- **VHDL-03** Can a pulse from a fast clock be missed by a slower one? [OPEN-LOGIC-CC]
- **VHDL-04** Is an asynchronous reset released without synchronising it to the clock, or is only one side of a clock crossing reset? [OPEN-LOGIC-RESET] [OPEN-LOGIC-CC]
- **VHDL-05** Is a clock made or switched by ordinary logic, although a clock enable would do? [INTEL-SYNC]
- **VHDL-06** Do new clocks and crossings have the timing constraints that the project gives to the others, and does a changed name still match the constraint file? [OPEN-LOGIC-CC]

## Processes and types

- **VHDL-07** Does a combinational process leave a signal without a value on some path, so that a latch arises? Check `if` without `else`, `case`, and outputs that only some states set. A clocked process keeps its value on purpose. [INTEL-LATCH]
- **VHDL-08** Is a signal missing in the sensitivity list of a combinational process, so that simulation and hardware differ? With `process(all)` this cannot happen. [OWN]
- **VHDL-09** Does the code read a signal in the same process right after assigning it and expect the new value? A signal changes only at the end of the process step, a variable at once. Count the resulting delay in clocks against the signals that go with it, such as valid and data. [OWN]
- **VHDL-10** Is a signal driven by two processes or instances, or is only a part of its bits ever driven? [OWN]
- **VHDL-11** Do widths fit in arithmetic and conversion: carry lost, `resize` that cuts off, `signed` against `unsigned`, wrong end of a `downto` or `to` range? Do `std_logic_arith` or `std_logic_unsigned` stand beside `numeric_std`, so that the meaning of an operator is unclear? [GHDL-IEEE] [CWE-190]
- **VHDL-12** Can an `integer` counter or an index leave its range? Simulation stops there, but hardware goes on with a cut value. Test the last count, zero, and generics with their smallest and largest value. [CWE-193] [OWN]

## Behaviour

- **VHDL-13** Can a state machine get stuck: a state without an exit, an awaited signal that may never come, or an abort in the middle of a transfer? Look at each new state with reset and error. [CWE-835]
- **VHDL-14** Does a handshake keep its rules? In a protocol with valid and ready, for example, data must stay unchanged until they are taken, and none may be lost or counted twice if the other side waits. Take the rules from the protocol of the project. [OWN]
- **VHDL-15** Do register addresses, bits and access rights still fit the software, the documentation and the package that defines them? [OWN]
- **VHDL-16** Does the test bench check the new behaviour itself, with an assertion of severity `error` or `failure`, or does it only produce waves? Does it end if the awaited event never comes? [OWN]

## Severity here

An error that shows only in hardware and by chance, such as a missing synchroniser, is High if normal operation uses the path. Do not lower it because the simulation passes. [OWN]
