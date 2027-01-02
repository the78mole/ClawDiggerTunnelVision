# ClawDiggerTunnelVision

> 🇩🇪 Deutsche Fassung: [README_de.md](README_de.md)

<p align="center"><img src="docs/logo.png" alt="ClawDiggerTunnelVision logo: a mole with round dark glasses looking through a magnifying glass, beetles crawling on its rim" width="320"></p>

[![Build](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/build.yml/badge.svg?branch=main)](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/build.yml)
[![Release](https://img.shields.io/github/v/release/the78mole/ClawDiggerTunnelVision?label=release)](https://github.com/the78mole/ClawDiggerTunnelVision/releases/latest)
[![GitHub Pages](https://img.shields.io/github/deployments/the78mole/ClawDiggerTunnelVision/github-pages?label=pages)](https://the78mole.github.io/ClawDiggerTunnelVision/)
[![CodeQL](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/codeql.yml/badge.svg?branch=main)](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/the78mole/ClawDiggerTunnelVision/badge)](https://scorecard.dev/viewer/?uri=github.com/the78mole/ClawDiggerTunnelVision)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/19100/badge)](https://www.bestpractices.dev/projects/19100)
[![OpenSSF Baseline](https://www.bestpractices.dev/projects/19100/baseline)](https://www.bestpractices.dev/projects/19100/baseline-1)
[![License: MIT](https://img.shields.io/github/license/the78mole/ClawDiggerTunnelVision)](LICENSE)
[![Renovate](https://img.shields.io/badge/renovate-enabled-brightgreen.svg)](https://renovatebot.com)

Self-hosted service that reviews GitHub pull requests with the Claude API and
open source static analysis. It writes a reviewer's guide, comments on the lines
and a check run with the result. Everyone can run it themselves, with their own
GitHub App and their own API key.

**Status:** The service is in use and still young. It reviews new pull requests and
every later push, answers commands and writes into the repositories that you name. How to set it up is
described in the [installation guide](docs/installation.md). For a single change on
your own computer there is the [dry run](#dry-run). Some parts are [still to come](#still-to-come).

## What it looks like

A finding in the pull request, here from [#58](https://github.com/the78mole/ClawDiggerTunnelVision/pull/58)
of this repository: the line, the severity, the reason, and after the next push the note that it is fixed.

<p align="center"><img src="docs/screenshots/pr-conversation.png" alt="Conversation at a line of a pull request: ClawDigger reports a finding of medium severity and later marks it as fixed with a commit, below it the answer of the author" width="800"></p>

The overview of the web page shows the limits, the queue and the last reviews. The figures and the
repositories `example/…` are sample data.

<p align="center"><img src="docs/screenshots/web-overview-en.png" alt="Web page, overview: used share of the limits for 5 hours, week and month, the queue with a button to start a review now, and the last reviews with result, lines and cost" width="800"></p>

<details><summary><b>More pictures:</b> reviewer's guide, list of findings, consumption</summary>

The reviewer's guide describes the change and names the order in which to read it:

<p align="center"><img src="docs/screenshots/pr-guide.png" alt="Reviewer's guide in a pull request: summary of the change, the result, and the parts in reading order with their files" width="800"></p>

The list of all findings, which follows every push:

<p align="center"><img src="docs/screenshots/pr-findings.png" alt="List of the findings of a pull request with their severity, every one marked as fixed with a commit and a reason" width="800"></p>

The consumption on the web page, with sample data:

<p align="center"><img src="docs/screenshots/web-consumption-en.png" alt="Web page, consumption: bar charts with the cost per day and per repository, below them tokens and cost for every repository and model" width="800"></p>

</details>

## What it does

- **Real analysers and a language model together:** the service brings open
  source static analysers and picks them by the language of the changed files.
  The model checks every message in the code before it becomes a finding.
- **Three searches:** the first compares the change with its purpose, the second
  follows failures, unknown values and effects on other places, the third looks
  for clean code only.
- **Additional rules for special fields:** KiCad, VHDL, embedded systems, FreeRTOS,
  Arduino and automotive, and for written requirements EARS, SOPHIST, INCOSE and
  ISO/IEC/IEEE 29148. They are switched off until a
  [setting](docs/installation.md#additional-rules-for-hardware-embedded-systems-and-vehicles) names them.
- **Criteria of the OpenSSF:** a pull request gets a finding if it removes a
  protection, such as the security policy or the signing of releases, or adds a compiled program.
  You can switch this off.
  The review of a whole repository shows
  [which criteria are missing](docs/installation.md#criteria-of-the-openssf).
- **Requirements in StrictDoc:** a fixed check, without the model, finds
  duplicate UIDs, missing parents, circles and requirements that no code names
  any more. The model gets the tree around every changed requirement. If you
  [switch it on](docs/installation.md#status-of-requirements), the review also says when a
  change makes another status necessary, or implements a requirement that nobody has approved, and
  [whether the links in the code](docs/installation.md#scope-of-relation-markers) are precise enough.
- **Known vulnerabilities in Rust packages:** a fixed check, without the model, compares a changed
  `Cargo.lock` with the current list of [RustSec](https://rustsec.org).
- **Few false alarms:** a counter-check tries to refute every finding before it
  is published.
- **Open rules:** the [review rules](internal/review/rules) are part of the
  repository, every one with its source. They also cover clean code.
- **Reviews in the pull request:** a guide that describes the change, a list of the
  findings by severity, a comment on each line, and the state among the checks. It
  never blocks a merge.
- **[Approval](docs/installation.md#approve-pull-requests), if you switch it on:** fixed rules
  approve a pull request once every finding is done and the checks are green.
- **Review after a push:** only the new part is read again. Fixed findings are marked,
  and their conversations closed if the app has the right to do so.
- **[Commands](#commands):** start a review, a deep review or a new guide with a comment.
- **Controlled cost:** limits for 5 hours, a week and a month. A review that has
  started is always finished. Every guide names the cost, the tokens and the
  number of reviewed lines. Reviews for outside contributors use the Batch API at
  half the price by default.
- **Your choice of models:** one Claude model each for the reviewer's guide, the
  review and the deep review.
- **Your rules for people and repositories:** you decide whose pull requests are
  reviewed and who may give commands or start a deep review. The file
  [`.clawdigger.yml`](docs/installation.md#settings-in-a-repository) in a repository
  changes the defaults there, and the folder `.clawdigger` can hold
  [your own review rules](docs/installation.md#your-own-rules). [All settings with their defaults](internal/starter/clawdigger_default.yml).
- **Any language:** reviews are in English unless the `.clawdigger.yml` of the
  repository names another language.
- **[Review of a whole repository](docs/installation.md#review-of-a-whole-repository):**
  started on the web page, after you have seen the expected cost, on request at a time of your
  choice and with the Batch API at half the price. The result becomes an issue. In a public repository, possible security holes only go into a private draft.
- **Web page for your network:** reviews, queue, limits and consumption, also the cost of
  every repository. There you activate the repositories in which the GitHub App is installed, and can pause them. It also shows whether an update is available. The page is
  [off by default](docs/installation.md#web-page), with an
  sign-in through GitHub or with a password.
- **[API and MCP server](docs/installation.md#api-and-mcp-server):** programs and language models such as
  Claude read reviews, findings and consumption in your network, and order reviews within a budget, each with an access token of its own. Off by default.
- **Safe with code from strangers:** code from pull requests is never
  executed, and the model gets no keys. Every review runs in a container without
  network and keys.
- **Self-hosted:** Docker Compose on arm64 and amd64, one SQLite file. No port has
  to be open to the internet. [Webhooks](docs/installation.md#webhooks) are optional and make
  commands faster.

### Commands

Write them at the beginning of a line in the conversation of a pull request. By default,
only maintainers may do so. The bot has the name of your GitHub App.

| Command | Effect |
| --- | --- |
| `@clawdigger review` | reviews what is new. Without an earlier review or without a new commit, it reads the whole change, at full cost |
| `@clawdigger review deep` | reads the whole change again with the better model |
| `@clawdigger review force` | the same as `review`, also beyond the limits |
| `@clawdigger guide` | writes the reviewer's guide again |
| `@clawdigger resolve` | closes all open conversations of the service |
| `@clawdigger help` | lists the commands |

The [installation guide](docs/installation.md#commands-in-a-pull-request) has the details.

### Still to come

- Models from other providers or from a server of your own, for example vLLM.
- A preliminary check of pull requests from strangers with a cheap model.
- Remembering findings that were rejected with a reason.
- A verdict that also takes the CI into account.
- The analysers opengrep and gitleaks.
- GitLab, once the service has proved itself on GitHub.

The [requirements](https://the78mole.github.io/ClawDiggerTunnelVision/requirements/)
describe all of this and its state.

### Static analysers

opengrep and gitleaks are planned, the others are connected.

| Language or file | Analysers |
| --- | --- |
| Python | ruff, opengrep |
| TypeScript, JavaScript, scripts in Vue, Svelte and Astro | oxlint, opengrep |
| HTML with its scripts and styles, CSS | biome |
| JSON, YAML, XML | syntax only, with parsers of our own |
| Rust | ast-grep with [rules of our own](internal/analysers/rust.yml), opengrep |
| Go | ast-grep with [rules of our own](internal/analysers/go.yml), opengrep |
| C, C++ | cppcheck, opengrep |
| VHDL | syntax only, with GHDL, if the rules `vhdl` are switched on |
| Shell | shellcheck |
| zsh | syntax only, with `zsh -n` |
| GitHub workflows | zizmor, actionlint with shellcheck, own check for arm64 through emulation on an x86 runner |
| Dockerfile | hadolint |
| Secrets in all files | gitleaks |

They only read the code. Tools that execute code from the repository, such as
clippy or ESLint with its plugins, are not started, and neither are go vet,
staticcheck and gosec. Formatting and style are left
to pre-commit and CI. A syntax error is reported only if the file was readable
before the change, and never for a template.

## Dry run

Reviews the change between two commits of a local repository and writes the
result to `clawdigger-review/review.md` and `review.json`. It publishes nothing.
In the folder of the repository:

```sh
mkdir -p ../result
export ANTHROPIC_API_KEY=...
docker run --rm --user "$(id -u):$(id -g)" --env HOME=/tmp --env ANTHROPIC_API_KEY \
  --volume "$PWD:/repository:ro" --volume "$PWD/../result:/result" --workdir /result \
  ghcr.io/the78mole/clawdiggertunnelvision-engine dry-run --repo /repository \
  --base "$(git merge-base main feature)" --head feature
```

- **It costs money:** the calls are billed to your API key. `--max-cost 2` starts
  no further call once 2 $ are spent. The last call can exceed the limit a little.
- **Your code goes to Anthropic:** the model gets the diff and every file that it reads.
- **Analysers:** the image has all of them. Without Docker, `go run ./cmd/clawdigger-engine dry-run` uses those
  that are installed, and the result says which ones did not run. opengrep and gitleaks are not connected yet.
- **Clean code:** `--principles DRY KISS` checks only these principles, and
  `--principles` without a code none. The
  [list of principles](docs/clean-code.md) explains all codes.
- **Additional rules:** `--rules openssf kicad vhdl` switches them on. The list replaces the
  default, which is `openssf`. `--rules` without a name switches all of them off.
- **Generated files** such as lock files and minified scripts are left out.

## Layout

| Path | Content |
| --- | --- |
| [`cmd`](cmd), [`internal`](internal) | The programs in Go: `clawdigger-coordinator` is the service and has the database, `clawdigger-broker` has the keys, `clawdigger-web` is the web page, `clawdigger-api` the API with the MCP server, `clawdigger-webhook` receives webhooks. `clawdigger-engine` does a review and the dry run, and `clawdigger-checkers` starts the static analysers. In their containers, `clawdigger-sandbox` starts both. `clawdigger-setup` creates the GitHub App |
| [`deploy`](deploy) | Docker Compose file, example of the settings, list of the analysers in the image |
| [`docs`](docs) | [Installation guide](docs/installation.md), [clean code principles](docs/clean-code.md), [database](docs/database.md) and logo |
| [`internal/review/rules`](internal/review/rules) | The review rules with their sources |
| [`tools/build_site.py`](tools/build_site.py) | Builds the overview page for GitHub Pages |
| [`tools/check_licenses.py`](tools/check_licenses.py) | Checks the licenses of all dependencies |
| [`req`](req) | Requirements as StrictDoc documents |
| [`tests`](tests) | Tests of the containers, the installation and the tools. Those of the programs stand next to their code |

## Building locally

You need the Go version of [`go.mod`](go.mod) and git.

```sh
go test ./...
go build -o bin/ ./cmd/...
bin/clawdigger-engine -version
```

Tests of analysers that are not installed are skipped. The image has all of them, and the workflow tests them there:

```sh
docker build --tag clawdigger:test .
docker run --rm --network none --entrypoint clawdigger-checkers clawdigger:test test
```

The small tools for the build in [`tools`](tools) are written in Python, see [CONTRIBUTING.md](CONTRIBUTING.md#development-environment).

## Versions and releases

[HISTORY.md](HISTORY.md) says what an update needs when a version changes more than usual.

Every push to `main` results in a new version. The workflow
[`Build`](.github/workflows/build.yml) computes it with
[`paulhatch/semantic-version`](https://github.com/PaulHatch/semantic-version)
from the commit messages since the last tag:

| Commit message | Effect | Example |
| --- | --- | --- |
| contains `!:` or `BREAKING CHANGE:` | first number | 1.4.2 becomes 2.0.0 |
| contains `feat:` or `feat(scope):` | middle number | 1.4.2 becomes 1.5.0 |
| anything else | last number | 1.4.2 becomes 1.4.3 |

The workflow sets the tag `v<version>`, creates a release and republishes
GitHub Pages:

- **Release:** `ClawDiggerTunnelVision-Requirements-v<version>.html` (requirements in one file).
  The notes consist of the section "Summary" of every pull request in it.
- **Signature:** `ClawDiggerTunnelVision-v<version>.intoto.jsonl` proves which commit and
  which workflow the files come from. Every image has such a proof, too.
- **Container images:** `ghcr.io/the78mole/clawdiggertunnelvision-coordinator`, and the same with `-broker`, `-engine`, `-web`,
  `-api` and `-webhook`, for amd64 and arm64, with the tags `<version>` and `latest`.
- **GitHub Pages:** the [overview page](https://the78mole.github.io/ClawDiggerTunnelVision/)
  with requirements, test report and coverage.

To check a file or an image with the [GitHub CLI](https://cli.github.com/):

```sh
gh attestation verify ClawDiggerTunnelVision-Requirements-v<version>.html --repo the78mole/ClawDiggerTunnelVision
gh attestation verify oci://ghcr.io/the78mole/clawdiggertunnelvision-coordinator:<version> --repo the78mole/ClawDiggerTunnelVision
```

For a pull request the workflow builds everything but publishes nothing. The
overview page is attached to the run as artifact `site`.

The workflow [`OpenSSF Scorecard`](.github/workflows/scorecard.yml) rates the security
practice of this repository after every push to `main` and once a week. The badge above
leads to the result. [`CodeQL`](.github/workflows/codeql.yml) searches the code and the
workflows for security flaws, also in every pull request. [`Fuzzing`](.github/workflows/fuzz.yml)
feeds random input to the parsers for text from strangers.

### Overview page

The start page on GitHub Pages shows key figures on tiles: implementation
status of the requirements, link to the code, tests and test coverage. Every tile leads to the details. The key figures
are also available in `/metrics.json`.

## Requirements

The requirements are StrictDoc documents in [`req/sdoc`](req/sdoc).
[`req/README.md`](req/README.md) describes the export and editing in the
browser. The current state of `main` is published at
<https://the78mole.github.io/ClawDiggerTunnelVision/requirements/>.

## Contributing

Bug reports, feature requests and pull requests are welcome.
[CONTRIBUTING.md](CONTRIBUTING.md) describes the workflow, the development
environment and the checklist for pull requests. Please report security
vulnerabilities as described in [SECURITY.md](SECURITY.md).

## License

ClawDiggerTunnelVision is licensed under the [MIT License](LICENSE).
