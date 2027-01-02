# Status of requirements

The repository has asked that the status of its requirements fits the code. The section "status of requirements" lists the names that the project uses for four stages, the requirements that the change touches, and those that are not finished yet. These rules extend `search.md`. They are about the status only, not about the wording of a requirement.

## What to look for

- **STA-01** An agreed requirement belongs to implemented if the code now fulfils its whole statement and this change added the last part. Read the full text in the document and go through it part by part: every condition, case and limit needs code that you have read. If a part is missing, the status is right, so report nothing. [OWN]
- **STA-02** An agreed or implemented requirement belongs to verified if, besides, an automated test that this change adds or extends would fail if the statement were broken. A test that only names the requirement, or that checks one part of several, is not enough. Name just the highest stage that is reached. [OWN]
- **STA-03** Does the change itself raise a status too far: to implemented although a part of the statement has no code, or to verified although no test proves it? Name the missing part. [OWN]
- **STA-04** Does the change remove or alter code or a test, so that an implemented or verified requirement no longer holds? Name the part that is lost and the status that fits now. If the change breaks the behaviour by mistake, report only the defect. [OWN]
- **STA-05** Does the change implement a proposed requirement, although nobody has approved it? Look in the list of unfinished requirements for one whose statement is clearly what the new code does. Look also at the touched ones, if code already named them before. Leave out those that the section marks as reported by the fixed check, and a change to code that already fulfilled the statement before. If the change itself raises the status from proposed, leave it out too: whoever merges it decides about that. [OWN]

## What not to claim

- **STA-06** The project decides what a status means. If its contribution guide or its documents say when a status applies, measure by that and not by the rules above. Never suggest a status that the section does not list, and do not judge a requirement whose status it does not list. [OWN]
- **STA-07** Similar words are no evidence. Code that only prepares, mentions or touches a requirement does not change its status. If you are not sure that the statement is fulfilled, broken or meant, report nothing. [OWN]
- **STA-08** Leave out what was already wrong before the change, such as an old requirement whose code has long been finished. [OWN]

## How to report

- **STA-09** A status that does not fit the code is enough for a finding, although nothing goes wrong when the program runs, and REF-13 does not refute it. In the counter-check, go through the statement again and drop the finding as soon as one part is open. [OWN]
- **STA-10** The severity is always Low. Use the status line in the document if the change touches it, otherwise the changed code or test that decides. Name the UID, the present status, the one that fits and the evidence with file and line. Put requirements that need the same step for the same reason into one finding. [OWN]
