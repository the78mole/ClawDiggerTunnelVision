# Review rules

The rules that ClawDiggerTunnelVision gives to the model. They are the default of every installation.

| File | Content |
| --- | --- |
| [`search.md`](search.md) | First search: what to look for in a change |
| [`sequence.md`](sequence.md) | Second search: failures, repetition, unknown values and effects on other places |
| [`verify.md`](verify.md) | Counter-check: how to refute a finding |
| [`severity.md`](severity.md) | Levels, and how to word a finding |
| [`clean-code.md`](clean-code.md) | Clean code rules by the grades of the Clean Code Developer initiative |
| [`SOURCES.md`](SOURCES.md) | Source of every rule, with its license |

Every rule has an ID and at least one source key. `[OWN]` marks a rule or a part of a rule that is our own judgement. The rules are written in our own words. If you add one, do not copy text from a source.

`sequence.md` (SEQ-09 is newer still and not yet measured), the section "How to look" in `clean-code.md` and DEC-06 in `verify.md` are newer than the trial on seven real pull requests of 30.12.2026.
