# EARS

These rules check requirements against the Easy Approach to Requirements Syntax: a few sentence patterns with fixed keywords and a fixed order. They extend `requirements.md`.

| Pattern | Keyword | When it fits |
| --- | --- | --- |
| Ubiquitous | none | holds all the time |
| State-driven | While | holds as long as a state lasts |
| Event-driven | When | a single event starts the response |
| Optional feature | Where | holds only for variants with a feature |
| Unwanted behaviour | If, then | response to a fault, a wrong input or another unwanted event |
| Complex | several of them | state and event together |

In other languages, take the words with the same meaning, in German for example "Solange", "Sobald" or "Wenn", "Falls … dann" and "Sofern … vorhanden ist". The word "Wenn" alone can mean an event, a state or a condition, so judge by the meaning.

## Pattern

- **EARS-01** Does the sentence have the order state, event, system, obligation word, response? Report a condition after the response above all if it is unclear to which part it belongs. [EARS]
- **EARS-02** Does the keyword fit the meaning? Common mistakes: "When" for a state that lasts, so that nobody knows whether the response also ends; "While" for a single moment; "If" for a normal event. [EARS] [OWN]
- **EARS-03** Is there exactly one named system that responds? A passive sentence without an actor, "it" or a user as the subject leaves open who has to do it. [EARS]
- **EARS-04** Is there at most one triggering event? Two events joined by "and" leave open whether they must come together or in which order, two joined by "or" usually belong in two requirements. Several states are allowed. From four on, suggest a table or a split. [EARS] [EARS-WIKI]
- **EARS-05** Is there at least one response that somebody can observe from outside the named system? Several responses to the same event are allowed. Report them only if they can be met or fail separately and the project tracks them one by one. [EARS] [OWN]
- **EARS-06** Does a requirement without a keyword really hold all the time? If its text, its parent or the code shows a condition, this condition belongs in the sentence. [EARS] [OWN]
- **EARS-07** Is a feature that only some variants have marked with "Where", and not with "If" or "When", as if it could come and go at runtime? [EARS] [OWN]

## Gaps that the patterns show

- **EARS-08** Does an event-driven requirement depend on something that can fail, such as an input, a connection or a time limit, without any requirement for the unwanted case? Search the whole document first. Name the one case that matters most. [EARS] [OWN]
- **EARS-09** Can two requirements be active at the same moment, because their states overlap or the same event starts both, and ask for responses that exclude each other? [OWN]
- **EARS-10** Does a state or event have a name that the document neither defines nor makes measurable, such as "in normal operation" or "when the load is high"? [OWN]
