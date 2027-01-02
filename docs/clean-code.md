# Clean code principles

Deutsche Fassung: [clean-code_de.md](clean-code_de.md)

ClawDigger puts the abbreviation of the principle in front of every clean code remark and links
it to this page. The same abbreviations choose in `.clawdigger.yml` which principles a repository
has checked:

```yaml
clean_code:
  principles: [DRY, KISS]
```

Without this setting, all of them apply. Clean code remarks never block. The principles come from
the initiative [Clean Code Developer](https://ccd_school.gitbooks.io/clean-code-developer-com/content/02grades/06_Red_Grade.html), the explanations are our own.
Some abbreviations, such as BOO, SCC and COMP, are less common elsewhere. The exact wording that the model
checks by stands under the ID of the rule in [`clean-code.md`](../internal/review/rules/clean-code.md).

| Abbreviation | Principle | Rule |
| --- | --- | --- |
| [DRY](#dry) | Don't repeat yourself | CC-RED-01 |
| [KISS](#kiss) | Keep it simple, stupid | CC-RED-02 |
| [BOO](#boo) | Beware of optimisations | CC-RED-03 |
| [FCOI](#fcoi) | Favour composition over inheritance | CC-RED-04 |
| [IOSP](#iosp) | Integration operation segregation principle | CC-RED-05 |
| [RCA](#rca) | Root cause analysis | CC-RED-06 |
| [SLA](#sla) | Single level of abstraction | CC-ORA-01 |
| [SRP](#srp) | Single responsibility principle | CC-ORA-02 |
| [SOC](#soc) | Separation of concerns | CC-ORA-03 |
| [SCC](#scc) | Source code conventions | CC-ORA-04 |
| [ISP](#isp) | Interface segregation principle | CC-YEL-01 |
| [DIP](#dip) | Dependency inversion principle | CC-YEL-02 |
| [LSP](#lsp) | Liskov substitution principle | CC-YEL-03 |
| [POLA](#pola) | Principle of least astonishment | CC-YEL-04 |
| [IHP](#ihp) | Information hiding principle | CC-YEL-05 |
| [OCP](#ocp) | Open closed principle | CC-GRN-01 |
| [TDA](#tda) | Tell, don't ask | CC-GRN-02 |
| [LOD](#lod) | Law of Demeter | CC-GRN-03 |
| [IRD](#ird) | Implementation reflects design | CC-BLU-01 |
| [YAGNI](#yagni) | You aren't gonna need it | CC-BLU-02 |
| [COMP](#comp) | Component orientation | CC-BLU-03 |

## DRY

**Don't repeat yourself**

Every piece of knowledge has one place in the code. If it stands in several, a later change has to reach all of them, and the one that is forgotten becomes an error. Code that only looks alike but changes for different reasons is not a repetition.

Example: The start of a billing month is worked out in three functions.

## KISS

**Keep it simple, stupid**

Of two solutions with the same behaviour, the one that a reader understands faster is the better one.

Example: A class with a registry decides between two fixed cases where one `if` is enough.

## BOO

**Beware of optimisations**

Faster code is often harder to read. Without a measurement or a stated reason, readability comes first.

Example: A loop is unrolled by hand, and nobody has measured whether it matters.

## FCOI

**Favour composition over inheritance**

A class that only wants to reuse code should hold an object of the other class instead of inheriting from it. Inheritance ties it to all the details of the base class.

Example: `Report` inherits from `Database` to be able to call `query()`.

## IOSP

**Integration operation segregation principle**

A function either calls other functions of the project (integration) or contains logic itself (operation). If it mixes both, neither the flow nor the logic can be tested alone.

Example: A function loads an order, calculates the discount in nested conditions and then calls the function that sends the invoice.

## RCA

**Root cause analysis**

A problem is solved where it arises. Covering the symptom leaves the cause in place, and it shows up again elsewhere.

Example: A delay of two seconds hides that nobody waits for the end of a write.

## SLA

**Single level of abstraction**

All lines of a function are on the same level: either the coarse flow or the fine detail. Jumps between them make the reader lose the thread.

Example: Between `load()` and `save()`, a function shifts single bits.

## SRP

**Single responsibility principle**

A unit has one reason to change. With two independent reasons, a change for one of them puts the other at risk.

Example: A class knows both the tax rules and the layout of the invoice.

## SOC

**Separation of concerns**

Unrelated concerns such as calculation, storage, display and logging stay apart, so that each can be understood, tested and replaced alone.

Example: The formula for the price stands in the middle of an SQL query and the HTML around it.

## SCC

**Source code conventions**

Names say what the code does, and comments explain why, not what. A wrong name misleads everyone who reads only the call. Personal taste is not a reason for a remark.

Example: `is_valid()` also returns true for entries that were never checked.

## ISP

**Interface segregation principle**

Nobody has to deal with methods or parameters that they do not need. Several small interfaces are better than a large one.

Example: A sensor that can only measure must implement `write()` and throws an error there.

## DIP

**Dependency inversion principle**

Core logic depends on an abstraction, not directly on a database, network or device. Then it can be tested without them.

Example: The function that calculates a bill opens the connection to the database itself.

## LSP

**Liskov substitution principle**

A subtype can stand wherever its base type is expected. It accepts the same inputs and keeps the same promises.

Example: A list of a special type refuses `append()`, although every caller of the base type may use it.

## POLA

**Principle of least astonishment**

A function does what its name and signature lead one to expect, and nothing else.

Example: `get_user()` creates the user if there is none.

## IHP

**Information hiding principle**

A public interface shows only what callers need. What is visible will be used, and then can hardly be changed.

Example: A method returns the internal dictionary, and callers start to change it.

## OCP

**Open closed principle**

A new variant can be added without changing existing code in several places. This only matters if more variants are already in sight.

Example: Every new file format needs another branch in four functions.

## TDA

**Tell, don't ask**

Tell an object what to do, instead of fetching its state, deciding outside and writing it back. The rule then stands in one place, next to the data.

Example: A caller reads the balance, compares it and sets a new one, instead of calling `withdraw()`.

## LOD

**Law of Demeter**

Code talks only to its direct neighbours. If it reaches through several objects, it depends on how distant parts are built. Chained calls on one builder or data structure are fine.

Example: `order.customer.address.country.tax_rate`

## IRD

**Implementation reflects design**

The code follows the documented architecture and its layers. Going around them makes the documentation wrong and the next change unpredictable.

Example: A page of the web interface writes into the database, although all others go through the service layer.

## YAGNI

**You aren't gonna need it**

Only what is needed now gets built. Options and layers in reserve cost reading, testing and care, and often do not fit when the need comes.

Example: A parameter `retries` that no caller ever sets.

## COMP

**Component orientation**

The program consists of parts with clear contracts that know as little of each other as possible, and never in a circle.

Example: The module for settings imports the web page, which itself needs the settings.
