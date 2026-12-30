# Automotive

These rules apply to software for control units and tools in vehicles. They extend `search.md`.

## How to look

- Look in the repository for the communication matrix (DBC, ARXML), the requirements, the safety goals and the coding standard. They are the measure. Without them, do not claim that a requirement of a standard is broken.
- These rules are no proof of conformity with ISO 26262, MISRA, ASPICE or a UN regulation. Never write that code conforms or does not conform to them. Do not quote rules of MISRA and give no numbers of them, unless an analyser message or a comment in the code names one.
- A deviation from a coding standard is a finding only if it leads to a defect, or if the project demands a reason for it and there is none.

## Communication

- **AUTO-01** Does the code read each signal as the matrix defines it: start bit, length, byte order, sign, factor, offset and unit? Calculate one example value by hand. [OWN]
- **AUTO-02** Does a change of a message reach all who send or receive it, also the simulation, the tests and the gateway? Is the length checked before the signals are read? [CWE-20] [OWN]
- **AUTO-03** Does the receiver notice that a cyclic message stopped, repeats or is stuck? Does it then use a substitute value or a safe state, and not the last value for ever? [AUTOSAR-E2E]
- **AUTO-04** If the message has a counter, checksum or data ID: are they checked before the content is used, calculated over the right bytes, and does the sender raise the counter with each message? What happens after a restart and at the wrap? [AUTOSAR-E2E]
- **AUTO-05** Are reserved and error values of a signal, such as "not available", taken for a measured value? [CWE-754]
- **AUTO-06** What does the control unit do after bus-off: does it come back, after a waiting time, and is the failure recorded? Can a permanent error lead to endless fast restarts? [LINUX-CAN]
- **AUTO-07** Are ID format and mask right: 11 or 29 bits, classic CAN or CAN FD with its lengths, and a filter that does not drop needed messages? [LINUX-CAN]
- **AUTO-08** Does a transport protocol handle its time limits, a full receiver, a wrong sequence number and an interrupted transfer? Is the announced length checked against the buffer? [LINUX-ISOTP] [CWE-787]

## Safety and diagnosis

- **AUTO-09** Does a reaction to a fault still take place in the time that the project sets, after the change of a cycle time, filter, counter or debouncing? Add the times up in the finding. [OWN]
- **AUTO-10** Does a safety function depend on data or code of a lower level without a check in between? Can a fault in the normal path also switch off its monitoring? Rely on the levels that the project itself states. [OWN]
- **AUTO-11** Is a fault set, confirmed, healed and stored as the project demands? Does clearing the fault memory also reset a reaction that must stay? [OWN]
- **AUTO-12** Can a diagnostic service write, reset, control outputs or start programming without the right session, unlocking and a check of the vehicle state, such as standstill? [UN-R155] [CWE-306]
- **AUTO-13** Is a key, a fixed seed or a way around the unlocking in the code? Is debug access or a test command still active in the delivered version? [UN-R155] [CWE-798]
- **AUTO-14** Does a software update check origin and integrity before it takes effect, and does an interrupted update leave a control unit that can start again? [UN-R155]

## State and time

- **AUTO-15** What happens at low voltage, during cranking, and when the ignition goes off and on again quickly? Are data stored completely before the supply ends? [CWE-754] [OWN]
- **AUTO-16** Does the code keep the network awake or prevent sleep, so that the battery drains, or does it lose its state on wake-up? [OWN]
- **AUTO-17** Can calibration data make a division by zero, an endless loop or an access outside a table? Are parameters checked when they are loaded? [CWE-369] [CWE-20]
- **AUTO-18** Does the change use memory from the heap, recursion or a loop without a fixed limit in a cyclic or safety function, although the rest of the project avoids it? [OWN]

## Severity here

Unintended driving, braking, steering or a missing warning is Critical if normal operation can lead to it. A failure of monitoring is High, also if a second fault is needed for harm. [OWN]
