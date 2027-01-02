# Review rules

The rules that ClawDiggerTunnelVision gives to the model. They are the default of every installation.

| File | Content |
| --- | --- |
| [`search.md`](search.md) | First search: what to look for in a change |
| [`sequence.md`](sequence.md) | Second search: failures, repetition, unknown values and effects on other places |
| [`verify.md`](verify.md) | Counter-check: how to refute a finding |
| [`severity.md`](severity.md) | Levels, and how to word a finding |
| [`clean-code.md`](clean-code.md) | Clean code rules by the grades of the Clean Code Developer initiative |
| [`requirements.md`](requirements.md) | What the sets for written requirements have in common. Goes with each of them |
| [`status.md`](status.md) | Whether the status of a requirement fits the change. Only with the setting `requirements: status` |
| [`scope.md`](scope.md) | Whether a `@relation` marker covers a sensible amount of code. Only with the setting `requirements: scope` |
| [`packs`](packs) | Additional rules for special fields. Only the last one is switched on by default: KiCad, VHDL, embedded systems, FreeRTOS, Arduino, automotive, for written requirements EARS, SOPHIST, INCOSE and ISO/IEC/IEEE 29148, and for the criteria of the OpenSSF |
| [`SOURCES.md`](SOURCES.md) | Source of every rule, with its license |

A repository can add [rules of its own](../../../docs/installation.md#your-own-rules) without a change here.

Every rule has an ID and at least one source key. `[OWN]` marks a rule or a part of a rule that is our own judgement. The rules are written in our own words. If you add one, do not copy text from a source.

`sequence.md`, the section "How to look" in `clean-code.md` and DEC-06 in `verify.md` are newer than the trial on seven real pull requests of 30.12.2026.

SEQ-09 to SEQ-16, COR-08, ERR-08, INP-06 to INP-08, SEC-12 and SEC-13 are newer still and not yet measured. Except for SEQ-09, they come from defects that reviews found in this project itself. Such rules can fit this project better than others, so measure them on other repositories.

GO-03 to GO-07 and the longer texts of GO-01 and GO-02 are not yet measured either.

The rules in `packs`, `status.md` and `scope.md` are not measured on pull requests yet. A new field needs a file there, a line in `Packs` in [`config.go`](../../config/config.go) and its sources. Repositories switch it on with its name.

The rules for vehicles contain no text and no numbers of MISRA, AUTOSAR or ISO 26262, because these documents are protected. They ask for the defects that such standards want to prevent, and never confirm that code conforms to one.

The sets for written requirements are a selection in our own words, too. Only the INCOSE set names the numbers of its source, because INCOSE allows the use of its summary with attribution. The set for ISO/IEC/IEEE 29148 was written without the protected text of clause 5.

The set for the criteria of the OpenSSF only holds what needs judgement. [`internal/openssf`](../../openssf) finds what a program can decide: protections that are gone, compiled programs, and the table for a whole repository.
