# Scope of @relation markers

The repository has asked that the markers that link code to requirements cover the smallest unit that makes sense, mostly a function. The section "scopes of @relation markers" lists markers that the change adds or changes, with the size of what they cover, and the limits of the project. These rules extend `search.md`. They are about what a marker covers only, not about the code or the wording of a requirement.

## What to look for

- **SCO-01** Does less than half of a long function serve the requirement that its marker names? Read the requirement and the function. Then a block around that part says more, if it reaches the smallest size of a block. Name the first and the last line of the part. [OWN]
- **SCO-02** Does a smaller share of the methods of a class, or of the functions of a file, serve the requirement than the limit asks for? Count those that serve it, including helpers that only they use. Then markers at these functions say more. Name them. [OWN]
- **SCO-03** Does a block leave out lines that the requirement needs, or does it cover more than half of its function? Then `scope=function`, or other borders, say more. [OWN]

## What not to claim

- **SCO-04** If the contribution guide of the project says something else about scopes, measure by that. [OWN]
- **SCO-05** A file without functions, such as a workflow, a table or a list of settings, can only have markers for blocks, lines or the whole file. Do not ask for functions there. A test may name the requirement for the whole function, whatever its length. [OWN]
- **SCO-06** Leave out markers that the section marks as reported by the fixed check, and those that the section does not list. Do not count lines or functions again. If a size is not counted, judge only what is obvious. [OWN]
- **SCO-07** If you are unsure which part serves the requirement, or the share is close to the limit, report nothing. [OWN]

## How to report

- **SCO-08** A scope that is too wide or too narrow is enough for a finding, although nothing goes wrong when the program runs, and REF-13 does not refute it. In the counter-check, count again and drop the finding as soon as the limit is kept. [OWN]
- **SCO-09** The severity is always Low. Use the line of the marker. Name the UID, the numbers and the scope that fits. Put markers with the same problem in one file into one finding. [OWN]
