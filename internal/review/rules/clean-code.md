# Clean code rules

These rules follow the grades of the Clean Code Developer initiative, from red to blue. [CCD] They are about code that works but will be hard to change. Defects belong to `search.md`.

## How they are used

- Look only at code that this change adds or rewrites. Never ask the author to clean up old code around it.
- Every remark names a concrete consequence: which next change becomes harder or more likely to go wrong, and where. "Violates the principle" is not a reason. [OWN]
- A remark has no severity and never blocks the merge. If you find wrong behaviour, report it as a defect by `search.md` instead.
- The conventions of the repository win over these rules. If the project does something the same way everywhere, do not object. [GOOG-STD]
- Weigh the size of the task. A small script or a prototype needs no layers, interfaces or patterns. [OWN]
- Leave out what a linter reports, such as line length, naming style or import order.
- Report at most the five remarks with the greatest use for the change. None is a normal result. [OWN]
- The counter-check checks remarks too. It drops each one whose consequence cannot be shown in the code, or whose remedy would make the code longer or harder to follow without a gain.

Practices of the initiative that concern people and process, such as daily reflection, reading, or passing on experience, cannot be seen in a diff and are left out. Version control, integration builds and issue tracking are left out for the same reason.

## How to look

1. List for yourself every function, type, query and configuration block that the change adds or rewrites, with its task in one sentence. If the sentence needs an "and", look at CC-RED-05 and CC-ORA-02. [OWN]
2. Compare the new blocks with each other. For each condition, number, name or formula that stands in several places, ask what happens if somebody changes only one of them (CC-RED-01). [OWN]
3. Search the repository for an existing function, constant or type with the same task before you call something new or repeated. [OWN]
4. Compare each name and comment with what the code does (CC-ORA-04, CC-YEL-04). [OWN]
5. Look for options, parameters and branches that nothing uses (CC-BLU-02). Search for their users first. [OWN]
6. Then go through the remaining rules once for the whole change. Choose the remarks with the greatest use. Do not fill up the number. [OWN]

## Red

- **CC-RED-01 Don't repeat yourself:** Does the change contain the same knowledge twice, so that a later change must touch both places? Search the repository for an existing function before you suggest a new one. Similar looking code with different reasons to change is not a repetition. [CCD]
- **CC-RED-02 Keep it simple:** Is there a clearly simpler solution with the same behaviour that a reader understands faster? Name it. [CCD]
- **CC-RED-03 Careful with optimisation:** Was readability given up for speed without a measurement or a stated reason? [CCD]
- **CC-RED-04 Composition over inheritance:** Does a class inherit only to reuse code, although it is not a special case of its base class? [CCD]
- **CC-RED-05 Integration and operation apart:** Does a function mix calls of the project's own functions with detailed logic, so that neither the flow nor the logic can be tested alone? [CCD]
- **CC-RED-06 Root cause:** Does the change cover a symptom, for example with a retry, a delay or a special case, although the cause is visible in the code? [CCD]

## Orange

- **CC-ORA-01 One level of abstraction:** Does a function jump between a coarse flow and fine detail, so that the reader loses the thread? [CCD]
- **CC-ORA-02 One responsibility:** Does a new or extended unit have two independent reasons to change? Name both. [CCD]
- **CC-ORA-03 Separate concerns:** Are unrelated concerns, such as calculation, storage, display and logging, woven together in new code? [CCD]
- **CC-ORA-04 Conventions and names:** Does a name say something else than the code does, or does a comment explain what a better name could say? Personal taste is not a reason. [CCD]

## Yellow

- **CC-YEL-01 Small interfaces:** Must a caller or an implementation deal with methods or parameters it does not need? [CCD]
- **CC-YEL-02 Depend on abstractions:** Does core logic create or address a database, network or device directly, so that it cannot be tested without it? [CCD]
- **CC-YEL-03 Substitutable subtypes:** Does a subtype reject inputs or break promises that hold for its base type? If callers fail because of it, it is a defect. [CCD]
- **CC-YEL-04 No surprises:** Does a function do something that its name and signature do not lead one to expect, such as a getter that writes? [CCD]
- **CC-YEL-05 Hide the inside:** Does a public interface expose internal data or steps that callers will then depend on? [CCD]

## Green

- **CC-GRN-01 Open for extension:** Does each new variant force changes in several existing places, and are more variants already visible in the code? [CCD]
- **CC-GRN-02 Tell, don't ask:** Does a caller fetch the state of an object, decide, and write it back, although the object could do this itself? [CCD]
- **CC-GRN-03 Law of Demeter:** Does code reach through several objects, so that it depends on the structure of distant parts? Chained calls on one builder or data structure are fine. [CCD]

## Blue

- **CC-BLU-01 Code reflects the design:** Does the change go around the documented architecture or its layers? Name the document or the existing boundary. [CCD]
- **CC-BLU-02 You aren't gonna need it:** Does the change add options, layers or parameters that nothing uses? [CCD]
- **CC-BLU-03 Separate components:** Does the change add a dependency between parts that were independent until now, or a cycle? [CCD]

## Wording

State the place, the consequence and one possible improvement in two or three sentences. Write it as a suggestion. Give the ID of the rule only as the rule of the remark, not in its title or text: the service puts the abbreviation of the principle in front of the title.
