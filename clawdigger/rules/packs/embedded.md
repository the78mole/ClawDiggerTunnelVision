# Embedded systems

These rules apply to code that runs on a microcontroller or next to hardware. They extend `search.md`, above all EMB-01 and EMB-02.

## How to look

- Find out the target first: controller, width of `int`, number of cores, cache, operating system. Look in the build files, the linker script and the start code. A rule that does not fit the target does not apply.
- List for each changed variable who reads and writes it: main loop, tasks, interrupts, DMA, a second core.
- Tests on the computer, tools and scripts in the same repository follow the ordinary rules.

## Interrupts and hardware access

- **EMB-03** Is a value that an interrupt changes read or written in several steps, such as a 32-bit value on an 8-bit controller, a structure, or a read-modify-write like `flags |= x`? [ARD-VOLATILE] [CWE-362]
- **EMB-04** Does an interrupt handler wait, allocate memory, print or do long work? Is its source acknowledged on every path, and not so late that an event is lost? [ARD-INT] [OWN]
- **EMB-05** Are interrupts switched off for a long time, or switched on at the end although they were off before? Restore the former state instead. [OWN]
- **EMB-06** Does code that runs while flash is erased or written, such as an interrupt handler, lie in flash or read constants from there? This only matters if the target cannot read during that time. [ESP-ISR]
- **EMB-07** Does a DMA buffer live until the transfer ends, is it aligned, and does it share no cache line with other data? Is the cache cleaned or invalidated where the controller has one? A local variable is gone when the function returns. [LINUX-DMA]
- **EMB-08** Is a peripheral used before its clock, pins and reset are set up, or are bits of a register overwritten that belong to another function? Are flags that are cleared by writing a one changed with read-modify-write? [OWN]

## Time and memory

- **EMB-09** Does waiting for a flag of the hardware end if the flag never comes? [CWE-835]
- **EMB-10** Is a time comparison right when the counter wraps? `now - start >= period` with unsigned values of the same width is; `now >= start + period` is not. [ARD-MILLIS] [CWE-190]
- **EMB-11** Does arithmetic overflow at the width of this target, for example `a * b` with 16-bit `int` although the result is stored in 32 bits? [ARD-INTTYPE] [CWE-190]
- **EMB-12** Can the stack overflow through a large local array, recursion or a format function? Does the heap fail or break into pieces after long operation, and does the code check the result of an allocation? [CWE-770] [OWN]

## Operation in the field

- **EMB-13** Is the watchdog fed in a place that keeps running although the important work hangs, such as a timer interrupt? Is it switched off, or does a new long step last longer than its time? [LINUX-WDT] [ESP-WDT]
- **EMB-14** What happens if the power fails during a write to flash or EEPROM? Look for a checksum, a second copy or a version, and for defaults if the data are unreadable. [ESP-NVS] [CWE-754]
- **EMB-15** Does the code write to flash or EEPROM at every pass or measurement? Name the resulting number of writes per day. [OWN]
- **EMB-16** Does an update check the image before it starts it, and does the device come back by itself if the new version does not run? When is the new version confirmed: before or after it has shown that it works? [ESP-OTA]
- **EMB-17** Is data from a bus, radio or serial line checked for length, checksum and plausible range before it is used? Can one lost byte shift all later messages? [CWE-20]
- **EMB-18** Does the byte order, alignment or padding of a structure that is sent or stored depend on compiler or controller? [OWN]
- **EMB-19** Do pins, addresses, clocks and divisors in the code still fit the schematic, device tree or documentation in the repository? [OWN]

## Severity here

A device that hangs, does not start again or cannot be updated in the field is High. If somebody can be hurt, see the level Critical. [OWN]
