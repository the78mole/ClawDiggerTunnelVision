# History

> 🇩🇪 Deutsche Fassung: [HISTORY_de.md](HISTORY_de.md)

What changed for reasons of security, and what an update needs. Everything else stands in the
[releases](https://github.com/the78mole/ClawDiggerTunnelVision/releases).

## ClawDigger in Go, January 2027

ClawDigger is written in Go now and consists of small programs, each in a container of its own with only what it needs.

| Part | What holds now |
| --- | --- |
| Keys | Only `broker` has them. It gives out tokens that hold for an hour, one repository and one purpose, and only for active repositories |
| Files of strangers | They are only read in containers without network, keys and data: a review in `engine-1` to `engine-4`, the static analysers in `checkers`. After each job, all programs are ended and all folders emptied |
| Requests to the model | The coordinator checks every request of a review and pays for it. Limits are checked before every request |
| Decisions | Only the coordinator has the database and decides about rights and orders. Web page, API and broker ask it, each over a socket of its own |
| Access tokens | They belong to the number of a repository, not to its name, and end when their creator may no longer sign in |
| GitHub App | It only works for the accounts in the settings and the owners of the repositories there, even if it is public and others install it |
| Web page | It only starts with a sign-in, or if the settings say that it is open to everyone |
| Limits | The checks of a review have limits for time, memory and output |

**Update:** [Update from an earlier version](docs/installation.md#update-from-an-earlier-version) says what to do.

- **Needed:** the new `compose.yml`, a sign-in for the web page, and new access tokens. If the app is installed in several
  accounts, also [`github.accounts`](docs/installation.md#several-accounts).
- **Taken over:** reviews, costs, limits, and what you have chosen on the web page. Only from version 0.43.0 on.
- **Way back:** possible at any time, because the earlier database is never changed.

**Gone:** the Python package in the release, the command `clawdigger`, and the image without an ending. What replaces them:

| Before | Now |
| --- | --- |
| `clawdigger status`, `show`, `review`, `publish` | `docker compose exec service /program status`, and so on |
| `clawdigger dry-run` | `clawdigger-engine dry-run`, see [README](README.md#dry-run) |
| `clawdigger analysers` | `clawdigger-checkers test` |
| `ghcr.io/the78mole/clawdiggertunnelvision` | the same with `-coordinator`, `-broker`, `-engine`, `-web`, `-api` or `-webhook` |

The addresses of the API and the tools of the MCP server stay as they are.
