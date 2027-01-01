# INCOSE

These rules follow the characteristics (C) and rules (R) of the INCOSE Guide to Writing Requirements, version 4. The numbers in brackets are those of the guide, the wording is ours. They extend `requirements.md`. Grammar, spelling and punctuation (R12 to R14) are left out unless they change the meaning.

## How to look

- **INC-01** Decide first what the statement is. A need says what stakeholders expect of the finished system, seen from outside. A requirement says what the system must do to meet the need. For a need, an indefinite article, the passive voice and a goal without a number can be enough, as long as the requirements derived from it make the goal measurable. Apply INC-04, INC-09, INC-13 and INC-21 in full only to requirements. [INCOSE-WEBINAR]
- **INC-02** Good wording does not make a requirement right. Look at the content too: compare values, functions and conditions with the parent, the source, and the model or diagram that the requirement comes from. Say in the finding what suffers, for example that it can be read in two ways or cannot be tested. [INCOSE-WEBINAR]

## Who does what

- **INC-03** (R1, C9) Does the statement follow the pattern that the project has agreed on? Without an agreed pattern there is no finding. [INCOSE-GTWR]
- **INC-04** (R2, R3) Is the responsible system the subject, in the active voice, and at the level of this document? A requirement for the system must not bind a single component, the user or the project team. The subject is the system itself, not one of its properties: "The pump must deliver …", not "The flow rate must be …". [INCOSE-GTWR] [INCOSE-WEBINAR]
- **INC-05** (R3, C10) Does the change mix duties of different parties in one set: the product, the project, a supplier, or the people who carry out a test? Each set is about one of them. [INCOSE-WEBINAR]
- **INC-06** (R31, C2) Does it prescribe a solution instead of the result, without a rationale? Interfaces, standards and constraints that the customer set are allowed. [INCOSE-GTWR]
- **INC-07** (R10, R20) Does it ask for an ability or a purpose, such as "be able to" or "in order to", so that it is open what must really happen? [INCOSE-GTWR]

## Precise words

- **INC-08** (R4, R36 to R38) Are terms, abbreviations and units defined and used in the same way everywhere? Name both places that differ. [INCOSE-GTWR]
- **INC-09** (R7) Does it contain vague words such as "some", "sufficient", "appropriate" or "typical" where a value is needed? [INCOSE-GTWR]
- **INC-10** (R8) Does a way out such as "if possible", "where practicable" or "as far as necessary" remove the obligation? [INCOSE-GTWR]
- **INC-11** (R9, R22) Is a list left open with "etc.", "such as" or "including", or does a group name stand for its members without saying which they are? [INCOSE-GTWR]
- **INC-12** (R24, R25) Does the statement need its heading or the sentence before it to be understood, for example because of "it" or "this"? [INCOSE-GTWR]
- **INC-13** (R5, R32) Is it clear whether one certain, any or each item is meant? [INCOSE-GTWR]
- **INC-14** (R16, R26) Does it demand something that no test can show, such as "never", "100 %" or the absence of a behaviour? A ban with a clear limit, for example in security or safety, is fine. [INCOSE-GTWR] [OWN]

## One thought

- **INC-15** (R18, R19, C5) Does one statement hold several requirements that can be met or fail separately? Parts of one behaviour that are always tested together are fine. [INCOSE-GTWR] [OWN]
- **INC-16** (R15, R17) Can "and" together with "or", "and/or", a slash or "unless" be read in two ways? Write out both readings. [INCOSE-GTWR]
- **INC-17** (R11, R21, R27, R28) Is every condition stated, and is it clear to which action it belongs? Is something binding hidden in brackets? [INCOSE-GTWR]
- **INC-18** (R27, C4) Does a statement without a condition claim to hold always, although it describes a response that only makes sense in a certain state or after an event? This is a common mistake. Look for the condition in the parent, the model or the code, and name it. Properties such as weight or colour need no condition. [INCOSE-WEBINAR] [OWN]
- **INC-19** (R23) Would a table, a diagram or an interface document say a complicated behaviour more clearly, and does a reference to one name the exact document and place? [INCOSE-GTWR]

## Numbers

- **INC-20** (R6, R33) Does each number have a unit and a tolerance or a range, and is it clear whether the limits belong to it? Do the digits promise more than the tolerance allows (R40)? [INCOSE-GTWR]
- **INC-21** (R34, C7) Is there a measurable target, and under which load or conditions does it hold? Words such as "minimum", "maximum", "optimal" or "nominal" are no target without a number. [INCOSE-GTWR] [INCOSE-WEBINAR]
- **INC-22** (R34) Is the target measured against something that moves or that nobody can look up, such as a competitor, a later year or "best practice"? It needs a number, or the exact clause of a standard. [INCOSE-WEBINAR]
- **INC-23** (R35) Do words such as "immediately", "until", "regularly" or "at the same time" stand where a time, a start and an end are needed? [INCOSE-GTWR]

## The set

- **INC-24** (C10, C13) Can the set for one system be understood without another set, and is it clear how this system relates to the larger one around it? Report a gap that this change opens. [INCOSE-WEBINAR]
- **INC-25** (R30, C11) Does the change state something twice, or against another requirement? Search for the object and the quantity, not just for the same words. [INCOSE-GTWR]
- **INC-26** (C1, C4, C8) Does the requirement follow from its parent or source, and do the children together still cover the parent after this change? [INCOSE-GTWR]
- **INC-27** (C6) Is there evidence in the repository that the requirement cannot be met, such as a limit of the hardware, a dependency or another requirement? Without evidence there is no finding. [INCOSE-GTWR] [OWN]
