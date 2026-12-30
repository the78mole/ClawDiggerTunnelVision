# Rules for the second search

The first search compares the change with its purpose, line by line. This one follows the changed code over time and with values that are not normal. It also looks at the places outside the change that depend on it, and at the tests of the change. It uses the rules of `search.md`, above all ERR, CON, INP-03, COR-05 and EMB-02. The questions here only say how to look.

## How to work

1. List for yourself what the change does with effects or memory: calls to other systems, stored or cached state, flags such as "sent" or "done", positions up to which something was read, waiting jobs, checks that protect something, and values that can be corrected later.
2. Go through the questions below for each of them. Read the whole function and the places that write the same state, not only the changed lines.
3. Report a finding only if you can name the sequence: what happens first, what second, and what is wrong at the end. A question without a wrong end is no finding.

## Questions

- **SEQ-01** The step fails. Has the code already noted it as done? Who repeats it, and when, also if no new event comes? Can a newer job or run replace the failed one, so that nobody ever makes up for it? [CWE-460] [CWE-252]
- **SEQ-02** The step runs a second time with other data: more, fewer or renamed elements, or an empty first result. Does the comparison or cache key that decides about "nothing new" contain everything that matters? [CWE-697]
- **SEQ-03** The connection, session or process ends and comes back. Which state is reset, which one survives, and do the two still fit together? [CWE-672]
- **SEQ-04** A value is unknown, missing, not a number or empty. Follow it through every comparison and check. Does a check that protects something then refuse, or is it skipped? A comparison with NaN is false in both directions. [CWE-636] [CWE-754]
- **SEQ-05** A value is stated first and corrected later, for example by a newer message, a setting or the real device. Does every reader get the corrected one, also for elements that are listed nowhere? [CWE-672]
- **SEQ-06** Two values that belong together are read at different times. What does the code do if one of them changed in between? [CWE-367]
- **SEQ-07** The change alters or removes something that other places use: a function, field, format, file name, topic or default. You receive a list of places that use changed names. Open those whose assumption the change could break. The list knows only names, so also search for text such as keys and paths. [OWN]
- **SEQ-08** The change adds or extends a list, table or case distinction. Does the repository hold another list of the same things, such as a specification, documentation, schema or test? Compare both entry by entry, with units and factors. Report a missing entry only if it can occur in operation. [OWN]
- **SEQ-09** The change adds or alters tests. For each one, name the error in the changed code that it is meant to catch, and follow whether it would really fail then. Look for expected values that are computed by the same code, input that never reaches the changed branch, conditions that are also true without the change, and comparisons so loose that a wrong result passes. Report a test only if you can name a realistic error that it lets through. [GOOG-LOOK]
- **SEQ-10** Two effects belong together, such as a note in one place and a change in another. Does the code record each of them, or only one? Let exactly the other one fail and follow the next run. [CWE-460] [OWN]
- **SEQ-11** Something waits in a queue or for a retry, and meanwhile a setting, a right or a chosen variant changes. Does every path check it again right before it acts? Compare the path with others that do the same kind of thing. [CWE-367] [OWN]
- **SEQ-12** The change replaces, shortens or removes data or text. Does the lost part still stand somewhere else, for everyone who needs it? [OWN]
- **SEQ-13** The code waits for a fixed time or for the end of something. Can the reason to wait disappear earlier, and who notices then? [OWN]
- **SEQ-14** A step costs money or cannot be undone. Does a retry of a later step run it again? Is its result lost if something fails right after it? Is its cost counted in every total and limit? [AWS-RETRY] [OWN]
- **SEQ-15** The code remembers up to where it has read, for example a time or a number. Does this position also move on if a full page holds only entries that are filtered out? What happens to an entry exactly at the position, and to one that is changed afterwards? [GH-PAGE] [OWN]
- **SEQ-16** The code decides what has changed or what belongs to a change. Are deleted elements missing because the set comes from the present state? Does a merge or an import bring in what others did? If two places decide the same question, do they agree in these cases? [OWN]
