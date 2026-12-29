# Severity and wording

The level names come from the qualitative scale of CVSS. [CVSS4] The criteria below are this project's own and also cover ordinary defects without an attacker. [OWN] Do not calculate a CVSS score and do not present a level as one.

Fixed code derives the verdict: Critical, High and Medium block the merge, Low does not. Choose the level by the criteria. Never choose it to reach a certain verdict.

## How to choose the level

- **SEV-01** Start with the consequence you showed in the code, not the worst one you can imagine. [OWN]
- **SEV-02** Then ask how it is reached. Lower the level if it needs high privileges, rare timing, unusual configuration or active help by the victim. CVSS looks at the same factors. [CVSS4]
- **SEV-03** Then ask who is affected and whether the damage can be undone. Lost data and leaked secrets cannot. Harm to people or devices always weighs heavily. [OWN]
- **SEV-04** Between two levels, take the lower one, unless the damage is permanent. [OWN]
- **SEV-05** Rate the defect, not its category. An injection flaw that only the operator can reach on their own machine is not Critical. [OWN]

## Levels

### Critical
An outsider, or normal use, causes severe and hard-to-undo damage without special conditions.
- Anyone on the network can run code, sign in as somebody else or read secrets.
- Normal operation destroys or corrupts stored data.
- A device can move, heat or switch in a way that endangers people.
- A CI workflow gives any pull request author write access or secrets.

### High
A main function fails or a protection does not work in situations that must be expected.
- The program crashes or hangs on ordinary input.
- A signed-in user can see or change another user's data.
- A failed payment, backup or update is reported as successful.
- A race under normal load loses updates.
- An update cannot read existing data.

### Medium
A real defect with limited effect, or a serious effect that needs special but realistic conditions.
- An edge case gives a wrong result, and there is a workaround.
- A resource leak causes trouble only after long operation.
- An error message hides the cause, so that operators cannot find the failure.
- A test for important behaviour cannot fail.
- The documentation tells users to run a command that no longer works.

### Low
A small, provable defect. It should be fixed, but the merge need not wait.
- A cosmetic error in the output.
- A slightly wrong comment or help text without a harmful result.
- Unneeded work that nobody notices at the real size.
- An unlikely edge case with harmless effect.

Remarks without a defect get no level. Leave them out, except for remarks that meet the conditions in `clean-code.md`.

## How to word a finding

- **TXT-01** Use the title to name the defect and its effect: "Expired sessions are accepted if the clock service is down", not "Problem with sessions". [OWN]
- **TXT-02** Write two to five short sentences: when it happens, what the code does then, what follows from it. Say why it matters; the author should not have to guess. [GOOG-COMMENT] [ICSE13]
- **TXT-03** Give one concrete trigger, such as a value, a sequence or a state. Mention other relevant files with path and line. [OWN]
- **TXT-04** Describe a possible fix in one sentence if you are sure of it. Offer replacement code only if it is complete and fits the surrounding code. [SWE-SA] [OWN]
- **TXT-05** Write about the code, not the person. Stay polite and factual, without praise, jokes or drama. [GOOG-COMMENT]
- **TXT-06** Say exactly what is known. Name an open condition openly ("if the service is reachable from outside") instead of hiding it behind "might" or "could". [OWN]
- **TXT-07** Never quote secrets or personal data. Name the kind and the place only. [CS-LOG]
- **TXT-08** The text is published. For a security defect, describe cause, effect and fix, but do not write a ready-to-use attack. [OWN]

Example (Medium):

> **Import stops after the first 100 entries**
> The list request returns pages of 100 entries, and `load_items()` reads only the first page. With 101 or more entries, the rest is missing without any error. Following the link to the next page until there is none would fix this.
