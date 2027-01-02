# Requirements

These rules apply to written requirements and go with each of the sets EARS, SOPHIST, INCOSE and ISO 29148 that the repository has switched on. They extend `search.md`.

## What counts as a requirement

- **REQ-01** Apply the sets only to statements that bind a system, a component or a process: entries of a requirements tool (StrictDoc, Doorstop, Sphinx-Needs, ReqIF), numbered requirements, acceptance criteria and sentences with the obligation word of the project in a specification. Leave out guides, changelogs, comments, examples, rationale, glossaries, headings and translations of a requirement that stands beside them. If you cannot tell, leave the text out. [OWN]
- **REQ-02** Judge only requirements that this change adds or rewrites. Read their parents, children, glossary and neighbours before you call something undefined, missing or contradictory: the answer often stands there. [OWN]

## What counts as a defect

- **REQ-03** For a requirement, the trigger is a reader who builds, tests or approves by it, the place is the exact words, and the consequence is what this reader gets wrong. Name two readings that lead to different results, or the test that nobody can write. "Breaks the rule" alone is not enough, except for REQ-04. [OWN]
- **REQ-04** The repository has asked for the form that a set describes. So report also a requirement that is clear but does not have this form, as Low. Put all such places of one document into one finding, with the UID or line of each and one corrected sentence as an example. This is not the taste or style that `search.md` and REF-13 leave out. [OWN]
- **REQ-05** The project decides first. If it has its own template, obligation words (such as "must" instead of "shall"), glossary or style guide, or writes all requirements in one consistent way on purpose, measure against that. Do not ask for a change that would make one requirement differ from all the others. [OWN]
- **REQ-06** The sets hold for every language. Look for the same meaning in the language of the requirement, not for English keywords. [OWN]
- **REQ-07** Several sets can forbid the same thing. Report it once, with the ID that fits best. If two sets ask for opposite things, follow the one that the project already uses, otherwise say nothing. [OWN]
- **REQ-08** Words on a list of weak words are only a hint. Automatic searches for them are wrong about half the time, most often with comparisons, negations and pronouns: a comparison with a stated number, a negation in a condition and a pronoun with just one possible referent are fine. [REQ-SMELLS]
- **REQ-09** Do not invent a missing value, limit or behaviour. Say what is open and who has to decide it. In a proposed wording, mark the gap with a placeholder. [OWN]
- **REQ-10** Never write that a requirement or a document conforms or does not conform to a standard or a guide. These rules are a selection in our own words and no proof. [OWN]

## Severity here

A weak wording is Low. It is Medium if the two readings lead to noticeably different behaviour, if the requirement contradicts another one, or if nobody can decide whether it is met. It is High only if the wrong reading endangers people, devices or data and nothing else in the document rules it out. [OWN]
