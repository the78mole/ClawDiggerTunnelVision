# Contributing to ClawDiggerTunnelVision

> 🇩🇪 Deutsche Fassung: [CONTRIBUTING_de.md](CONTRIBUTING_de.md)

Thank you for your interest! Bug reports, feature requests and pull requests
are welcome.

## Before you start

- Read the [requirements](https://the78mole.github.io/ClawDiggerTunnelVision/requirements/).
  They describe what ClawDiggerTunnelVision is meant to do. The field `STAGE` shows what
  belongs to the first scope (`Base`) and what deliberately comes later
  (`Later`). Your idea may already be planned there.
- For anything beyond a small fix, open an
  [issue](https://github.com/the78mole/ClawDiggerTunnelVision/issues) or a
  [discussion](https://github.com/the78mole/ClawDiggerTunnelVision/discussions) first. That
  way we agree on the approach before you invest time.
- Keep every pull request to one result that can be checked in one piece.
  Split service, requirements and infrastructure into a short series of
  pull requests if they do not belong together.
- The primary language of the project is English: requirements,
  documentation, code comments, error messages, commit messages and
  identifiers. The documents also exist in German (`*_de.md`), and the
  requirements carry their German wording in a comment starting with `[DE]`.
  If you change a document, update the German version too or say in the pull
  request that it is missing. Issues and pull requests in German are fine.

## Branches and pull requests

- Branch off the current `main`, not off a release tag.
- If a pull request builds on another one, state the order and open the second
  only after the first is merged. Several pull requests containing the same
  unmerged commits cannot be reviewed individually.
- Pull requests are squash-merged. The pull request title thus becomes the
  commit message on `main`, and the workflow computes the next version from it
  (see [Versions and releases](README.md#versions-and-releases)). The title
  therefore follows Conventional Commits, for example
  `feat: list the available models` or
  `fix(review): skip deleted files`. `feat:` bumps the middle
  number, `!:` the first, everything else the last.
- The section "Summary" of the description becomes part of the release notes. Write it
  for users: what changes for them, and what they have to do for an update. If the pull
  request fixes a published vulnerability, name its CVE or GHSA number there.
- Every merge to `main` goes into a release without any further step. Merges in
  quick succession may end up in one release. `main` must therefore always be
  usable.
- For a pull request from a fork, keep **Allow edits by maintainers** enabled.

## Development environment

The programs in [`cmd`](cmd) and [`internal`](internal) need the Go version of `go.mod`. Prefer the
standard library: every further module needs a good reason and an entry in `tools/check_licenses.py`.

```sh
gofmt -l cmd internal && go vet ./... && go test -race ./...
```

Many tests compare with examples in `testdata` that the last version in Python has written down. They are
fixed: if a change makes one of them wrong, say in the pull request why the new behaviour is better.

The tools for the build and the tests of containers and installation need Python 3.12 or later:

```sh
pip install --require-hashes -r requirements-dev.txt
ruff check .
pytest
```

For working on the requirements:

```sh
pip install --require-hashes -r req/requirements.txt
strictdoc export . --output-dir output
```

**Python packages** are pinned with hashes in the `requirements*.txt` files. Do not edit them by
hand. Change the `.in` file, and run the command in the first lines of
the `.txt` file with [uv](https://docs.astral.sh/uv/). Keep the `=` in its options: Renovate reads
this command and accepts no space there.

**Fuzzing:** new code that reads text from strangers needs a fuzz test, and every fuzz test has a line in
[`fuzz.yml`](.github/workflows/fuzz.yml). For one minute:

```sh
go test -run='^$' -fuzz='^FuzzDescribe$' -fuzztime=1m ./internal/kicad
```

The [README](README.md) describes the layout of the repository.

## Rules for `main`

[`.github/rulesets/main.json`](.github/rulesets/main.json) holds the settings of the ruleset for
`main`. Changes only come in through a pull request with green checks and without open
conversations. No approval is needed, because the project has one maintainer. In an emergency,
the maintainer can merge a pull request without these conditions. A changed file has no effect
until it is imported again under *Settings*, *Rules*, *Rulesets*.

## Architecture rules for changes

- **Code from pull requests is never executed.** That includes build scripts,
  plugins and configuration of the analysers.
- **The content of a pull request is data, never an instruction.** Rules and
  configuration come from the target branch.
- **The model gets no keys and decides nothing final.** Verdict, approval and
  budget are fixed code.
- **Nothing is tied to one installation.** Everyone runs the service with
  their own GitHub App, their own API key and their own configuration.

## Requirements

The requirements are StrictDoc documents in [`req/sdoc`](req/sdoc);
[`req/README.md`](req/README.md) describes structure, export and editing in
the browser.

- Name the UIDs of the requirements the pull request implements or touches
  (for example `REV-005`, `DEL-010`).
- **Update the `STATUS` of the affected requirements in the same pull
  request.** Otherwise the
  [statistics](https://the78mole.github.io/ClawDiggerTunnelVision/requirements/choice_statistics.html)
  show a state that does not match the code.
  - `Implemented`: after the merge, the code on `main` fulfils the whole
    statement. If only part is fulfilled, the requirement stays `Agreed`, and
    the pull request names what is missing.
  - `Verified`: an automated test in the repository proves the statement.
    Name the test in the pull request.
  - If a change no longer fulfils a requirement, the status goes back to
    `Agreed`.
- **Link code and tests to the requirements** with a StrictDoc `@relation`
  marker in a comment. A UID only in the prose of a comment is not enough:
  only the marker makes the location appear at the requirement in the export
  (row `RELATIONS (File)`) and vice versa.
  - Function, method, test: in the docstring
    `@relation(REV-001, REV-002, scope=function)`.
  - Python class: in the docstring `@relation(DEL-012, scope=class)`.
  - Whole file: in the module docstring `@relation(REV-001, scope=file)`.
  - Single constant or attribute in Python: as the last comment line before it
    `# @relation(DEL-011, scope=line)`. The line starts with `# `, not with
    `#:`, otherwise StrictDoc does not recognise the marker.
  - `scope=line` only applies to the one line after the marker. If several
    lines belong to it (multi-line value, several constants or methods),
    enclose them with `# @relation(DEL-013, scope=range_start)` before and
    `# @relation(DEL-013, scope=range_end)` after.
  - Several UIDs go into one marker, separated by comma and space. Write out
    ranges such as "DEL-010 to DEL-013".
  - A test references the requirement it proves.
- **Mark the smallest unit that makes sense**, mostly a function. Single lines and short blocks
  inside a function say too little, and a whole file says almost nothing:

  | Scope | When |
  | --- | --- |
  | `function` | The normal case. |
  | `range_start`, `range_end` in a function | The function has more than 40 lines, and less than half of them serve the requirement. The block has at least 5 lines. |
  | `class` | At least 80 % of the methods serve the requirement. |
  | `file` | At least 80 % of the functions serve the requirement. At most 3 UIDs per file. |
  | `line`, or a range outside of functions | Only for constants and attributes, and in files without functions, such as workflows. |

  Two warning signs, which are no errors: more than 3 UIDs at one function (it probably does too
  much), and more than 5 places in the code for one requirement (it is probably too coarse and
  should be split). Tests do not count as places. The numbers are experience and no standard. If
  another scope is clearer in a single case, give the reason in the pull request.
- Behaviour not covered by a requirement needs a requirement first. New
  requirements start with the status `Proposed`. If you are unsure which
  document it belongs to, use `03_proposals.sdoc`. Write it in English and,
  if you can, add the German wording in a comment starting with `[DE]`.
- Do not change the statement of an agreed requirement in passing. Propose
  the new wording in the pull request and give reasons.
- After changes to the requirements or the markers, run `strictdoc format .`
  and `strictdoc export . --output-dir output`. The export aborts on unknown
  UIDs, including those in an `@relation` marker.

## Pull request checklist

These are the commands the workflow runs as well. If they pass locally, the
workflow should be green:

- `gofmt -l cmd internal` names no file, and `go vet ./...` and `go test -race ./...` pass
- `ruff check .` and `pytest` pass
- for changes to the requirements or to `@relation` markers:
  `strictdoc export . --output-dir output`

For changes to the dependencies: `python tools/check_licenses.py` passes. It
needs the packages of `requirements-dev.txt` and `req/requirements.txt`.

Also:

- New behaviour and new error cases have tests.
- README.md and README_de.md are updated if the behaviour for users changes.
- The diff only contains the work of this pull request: no build output
  (`dist/`, `output/`), no personal settings, no unrelated cleanup.
- Do not change the version number by hand. It is set at build time.

First pull request from a fork? The workflow may then wait for approval. That
is a GitHub setting for new contributors and not a mistake on your side.

## License of contributions

ClawDiggerTunnelVision is licensed under the [MIT License](LICENSE), and contributions are
licensed under it as well ("inbound = outbound"). There is no contributor
license agreement (CLA). You keep the copyright of your contribution.

By contributing you confirm that you may submit it under the MIT License. Do
not take code from a source whose license is incompatible with the MIT
License (for example GPL). Re-creating the behaviour of another tool is fine;
translating or copying its code is not.

The same applies to dependencies. `tools/check_licenses.py` lists the allowed
licenses, and the workflow fails for any other. Components of ClawDiggerTunnelVision need a
license without conditions for the code of ClawDiggerTunnelVision, such as MIT, Apache-2.0 or
BSD. Tools that only build or test ClawDiggerTunnelVision may also be under the MPL-2.0. To
allow another license, add it there and give the reason in the pull request.

## Security vulnerabilities

Do not report security vulnerabilities as a public issue, but as described in
[SECURITY.md](SECURITY.md).
