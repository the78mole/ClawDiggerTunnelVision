# Arduino

These rules apply to sketches and libraries for Arduino boards, also with PlatformIO. They extend `search.md`, above all EMB-01.

Find out the board first, in `platformio.ini`, a workflow or the documentation. Many of these rules only hold for 8-bit AVR boards such as the Uno. In a small sketch, a short `delay()` or a global variable is no defect.

- **ARD-01** Does `delay()` or a waiting loop stop something that must go on meanwhile, such as reading a sensor, a safety switch, a network connection or a watchdog? Name what is missed. [ARD-DELAY]
- **ARD-02** Is `millis()` or `micros()` stored in a signed or shorter type, or compared so that it fails when the counter wraps, after about 50 days or 71 minutes? [ARD-MILLIS]
- **ARD-03** Does an interrupt function use `delay()`, `Serial` or `millis()` as a running clock? [ARD-INT]
- **ARD-04** Is a variable that is shared with an interrupt function `volatile`, and is one with more than a byte read with interrupts off on an 8-bit board? [ARD-VOLATILE]
- **ARD-05** Does the pin of `attachInterrupt()` support interrupts on this board, and is it translated with `digitalPinToInterrupt()`? [ARD-INT]
- **ARD-06** Does a calculation exceed the 16 bits of `int` on AVR, for example `60 * 1000`? [ARD-INTTYPE]
- **ARD-07** Is `delayMicroseconds()` called with more than 16383? The delay can then be much too short. [ARD-DELAYUS]
- **ARD-08** Does repeated joining of `String` objects in `loop()` use up the little memory of the board over time? Is data in `PROGMEM` read like ordinary memory on AVR? [ARD-PROGMEM] [OWN]
- **ARD-09** Is a pin used twice, or one that the board needs for the serial line, I2C, SPI, flash or booting? Is an output set to its safe level before or right after `pinMode()`? [OWN]
- **ARD-10** Does the sketch hang for ever at start if a sensor, network or serial monitor is missing, for example in `while (!Serial)`, although the device runs without a computer? [CWE-835] [OWN]
- **ARD-11** Does reading a serial line, sensor or network take "no data" for a value, such as -1 from `read()` or NaN from a sensor library? [CWE-754]
- **ARD-12** Is a password or key for a network in the sketch? See SEC-07. An example file with placeholders is fine. [CWE-798]
