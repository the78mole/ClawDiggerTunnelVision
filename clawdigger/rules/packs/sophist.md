# SOPHIST

These rules follow the idea of the SOPHIST set of rules: when people put knowledge into words, they leave things out, generalise and distort. Each rule asks for what the sentence lost. They extend `requirements.md`. They have our own numbers, not those of SOPHIST, because these differ between editions.

## Processes

- **SOPH-01** Is the sentence passive, so that the one who acts is missing? [SOPHIST-RULES]
- **SOPH-02** Does a noun hide a process that has steps, inputs and results of its own, such as "the registration" or "after the evaluation"? It is a defect only if the document does not describe this process anywhere. [SOPHIST-RULES]
- **SOPH-03** Is the process hidden in a weak verb with a noun, such as "perform a check" or "zur Anzeige bringen", or in an adjective? Name the full verb that says it. [SOPHIST-RULES]
- **SOPH-04** Does the verb lack an answer that matters for the result: who, what, to whom, from where, when, how often, how? Ask only for what the reader needs in order to build or test it. [SOPHIST-RULES]
- **SOPH-05** Is something possible or impossible ("can", "may", "cannot") without saying by what, for whom or under which condition? [SOPHIST-RULES]

## Things and quantities

- **SOPH-06** Does a word such as "all", "each", "always", "never", "none" or "only" claim more than can hold? Name the one exception that is visible in the document or in the code. Without one, there is no finding. [SOPHIST-RULES]
- **SOPH-07** Is it open which ones and how many are meant, as with "the data", "the users" or a plural without an article? [SOPHIST-RULES]
- **SOPH-08** Does a noun stand for something that neither the glossary nor the document defines, or do two nouns stand for the same thing? [SOPHIST-RULES]
- **SOPH-09** Does a comparison or a superlative, such as "faster", "better" or "most suitable", lack what it is compared with, how it is measured or the allowed deviation? [SOPHIST-RULES]
- **SOPH-10** Is a property such as "simple", "fast", "secure" or "user-friendly" required without a measure? [SOPHIST-RULES] [REQ-SMELLS]

## Conditions and structure

- **SOPH-11** Does a condition leave out the other case? Report it if the other case can occur, no other requirement covers it, and its behaviour is not obvious. [SOPHIST-RULES]
- **SOPH-12** Does the sentence silently assume something that must hold for it to make sense, such as an existing connection or a user who is signed in? [SOPHIST-RULES]
- **SOPH-13** Does a word of time such as "after", "before" or "as soon as" hide a condition: what holds if the earlier step never ends or fails? [SOPHIST-RULES]
- **SOPH-14** Is a reason, a purpose or a hint at the solution mixed into the obligation, so that it is unclear whether it is binding too? It belongs in the comment or in a requirement of its own. [SOPHIST-RULES]
- **SOPH-15** Do filler words or repetition hide the statement? [SOPHIST-RULES]

## Sentence template

- **SOPH-16** Can the sentence be read by the template: condition, system, obligation word, kind of activity, object, full verb? [RUPP-TEMPLATE]
- **SOPH-17** Is it clear which kind of activity is meant: the system acts on its own, it offers a user the possibility to do something, or it reacts to another system? A mix-up changes who has to start the process. [RUPP-TEMPLATE]
- **SOPH-18** Does the obligation word say how binding the requirement is, in the same way as in the rest of the document? Mixed words, such as "shall" and "should" or "muss" and "sollte", are a defect if their difference is not defined or obviously not meant. [RUPP-TEMPLATE]
