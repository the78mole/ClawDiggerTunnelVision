# ClawDiggerTunnelVision

> 🇩🇪 Deutsche Fassung: [README_de.md](README_de.md)

<p align="center"><img src="docs/logo.png" alt="ClawDiggerTunnelVision logo: a mole with round dark glasses looking through a magnifying glass, beetles crawling on its rim" width="320"></p>

[![Build](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/build.yml/badge.svg?branch=main)](https://github.com/the78mole/ClawDiggerTunnelVision/actions/workflows/build.yml)
[![Release](https://img.shields.io/github/v/release/the78mole/ClawDiggerTunnelVision?label=release)](https://github.com/the78mole/ClawDiggerTunnelVision/releases/latest)
[![GitHub Pages](https://img.shields.io/github/deployments/the78mole/ClawDiggerTunnelVision/github-pages?label=pages)](https://the78mole.github.io/ClawDiggerTunnelVision/)
[![License: MIT](https://img.shields.io/github/license/the78mole/ClawDiggerTunnelVision)](LICENSE)
[![Renovate](https://img.shields.io/badge/renovate-enabled-brightgreen.svg)](https://renovatebot.com)

Self-hosted service that reviews GitHub pull requests with the Claude API and
open source static analysis. It writes a reviewer's guide, inline comments and
a check run with a verdict. Everyone can run it themselves, with their own
GitHub App and their own API key.

**Status:** In preparation. The service already runs: it reviews new pull requests
and keeps the results to itself. It does not write to GitHub yet. How to set it up is
described in the [installation guide](docs/installation.md). For a single change on
your own computer there is the [dry run](#dry-run). What is still to come is described in the
[requirements](https://the78mole.github.io/ClawDiggerTunnelVision/requirements/).

## What it is meant to do

- **Real analysers and a language model together:** the service brings open
  source static analysers and picks them by the language of the changed files.
  The model checks every message in the code before it becomes a finding.
- **Three searches:** the first compares the change with its purpose, the second
  follows failures, unknown values and effects on other places, the third looks
  for clean code only.
- **Additional rules for special fields:** KiCad, VHDL, embedded systems, FreeRTOS,
  Arduino and automotive. They are switched off until a
  [setting](docs/installation.md#additional-rules-for-hardware-embedded-systems-and-vehicles) names them.
- **Requirements in StrictDoc:** a fixed check, without the model, finds
  duplicate UIDs, missing parents, circles and requirements that no code names
  any more. The model gets the tree around every changed requirement.
- **Few false alarms:** a counter-check tries to refute every finding before it
  is published. Rejections with a reason are remembered.
- **Open rules:** the [review rules](clawdigger/rules) are part of the
  repository, every one with its source. They also cover clean code.
- **Controlled cost:** limits for 5 hours and for a week. A review that has
  started is always finished. Every comment names the cost, the tokens and the
  number of reviewed lines.
- **Your choice of models:** one model each for the reviewer's guide, the
  review and the deep review, from Anthropic or from a server of your own, for
  example vLLM.
- **Your rules for people and repositories:** you decide whose pull requests are
  reviewed and who may start a deep review. A file in the repository changes the
  defaults. Pull requests from strangers can get a preliminary check with a
  cheap model.
- **Safe with code from strangers:** code from pull requests is never
  executed, and the model gets no keys.
- **Self-hosted:** Docker Compose on arm64 and amd64, one SQLite file, with a
  webhook or without an open port.

### Static analysers

opengrep and gitleaks are planned, the others are connected.

| Language or file | Analysers |
| --- | --- |
| Python | ruff, opengrep |
| TypeScript, JavaScript, scripts in Vue, Svelte and Astro | oxlint, opengrep |
| HTML with its scripts and styles, CSS | biome |
| JSON, YAML, XML | syntax only, with the parsers of Python |
| Rust, Go | opengrep |
| C, C++ | cppcheck, opengrep |
| Shell | shellcheck |
| zsh | syntax only, with `zsh -n` |
| VHDL | syntax only, with GHDL, if the rules `vhdl` are switched on |
| GitHub workflows | zizmor, actionlint with shellcheck |
| Dockerfile | hadolint |
| Secrets in all files | gitleaks |

They only read the code. Tools that execute code from the repository, such as
clippy or ESLint with its plugins, are not started. Formatting and style are left
to pre-commit and CI. A syntax error is reported only if the file was readable
before the change, and never for a template.

## Dry run

Reviews the change between two commits of a local repository and writes the
result to `clawdigger-review/review.md` and `review.json`. It publishes nothing.

```sh
pip install -e .
export ANTHROPIC_API_KEY=...
clawdigger dry-run --repo ../project --base "$(git -C ../project merge-base main feature)" --head feature
```

- **It costs money:** the calls are billed to your API key. `--max-cost 2` starts
  no further call once 2 $ are spent. The last call can exceed the limit a little.
- **Your code goes to Anthropic:** the model gets the diff and every file that it reads.
- **Analysers:** the dry run uses ruff, shellcheck, zizmor, actionlint, hadolint,
  oxlint, cppcheck, biome, zsh and GHDL if they are installed. The result says which
  ones did not run. opengrep and gitleaks are not connected yet.
- **Clean code:** `--principles DRY KISS` checks only these principles, and
  `--principles` without a code none. All codes are in
  [`settings.py`](clawdigger/settings.py).
- **Additional rules:** `--rules kicad vhdl` switches them on.
- **Generated files** such as lock files and minified scripts are left out.

## Layout

| Path | Content |
| --- | --- |
| [`clawdigger`](clawdigger) | The service in Python. It writes only into the repositories that you name |
| [`deploy`](deploy) | Docker Compose file, example of the settings, list of the analysers in the image |
| [`docs`](docs) | [Installation guide](docs/installation.md) and logo |
| [`clawdigger/rules`](clawdigger/rules) | The review rules with their sources |
| [`tools/build_site.py`](tools/build_site.py) | Builds the overview page for GitHub Pages |
| [`tools/check_licenses.py`](tools/check_licenses.py) | Checks the licenses of all dependencies |
| [`req`](req) | Requirements as StrictDoc documents |
| [`tests`](tests) | Tests |

## Building locally

You need Python 3.12 or later.

```sh
pip install -r requirements-dev.txt -e .
pytest
clawdigger --version
```

Tests of analysers that are not installed are skipped. To run them too, install
`deploy/analysers/requirements.txt` with pip, `deploy/analysers` with `npm ci`
(its `node_modules/.bin` has to be in `PATH`), zsh and GHDL, as the workflow does.

## Versions and releases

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

- **Release:** the Python package `clawdigger-<version>-py3-none-any.whl` and
  `ClawDiggerTunnelVision-Requirements-v<version>.html` (requirements in one file).
- **Container image:** `ghcr.io/the78mole/clawdiggertunnelvision` for amd64 and
  arm64, with the tags `<version>` and `latest`.
- **GitHub Pages:** the [overview page](https://the78mole.github.io/ClawDiggerTunnelVision/)
  with requirements, test report and coverage.

For a pull request the workflow builds everything but publishes nothing. The
overview page is attached to the run as artifact `site`.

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
