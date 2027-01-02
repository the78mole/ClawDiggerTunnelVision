# Database

Deutsche Fassung: [database_de.md](database_de.md)

The service remembers everything in one SQLite file, `coordinator.sqlite3` in the volume `data`.
This page shows its 23 tables in schema version 1 and how they belong together. The
definition is in [`internal/store/store.go`](../internal/store/store.go).

Only the container `service` can reach the file. The web page, the API and `broker` ask the service, each
over a socket of its own.

## Overview

Almost everything belongs to a job. A job is one review of one state of a pull request, or of
a whole repository.

```mermaid
erDiagram
    direction LR
    repositories ||--o{ jobs : "repository"
    repositories ||--o| setups : "repository"
    repositories ||--o{ commands : "repository"
    repositories ||--o{ notes : "repository"
    repositories ||--o{ told : "repository"
    commands |o..o{ jobs : "comment"
    jobs ||--o{ answers : "job"
    jobs ||--o{ requests : "job"
    jobs ||--o{ batches : "job"
    jobs ||--o{ spending : "job"
    tokens |o..o{ batches : "payer"
    tokens |o..o{ spending : "payer"
    jobs ||--o| reviews : "job"
    reviews ||--o| posts : "job"
    jobs ||--o| checks : "job"
    commands |o..o{ posts : "comment"
    jobs ||--o| wholes : "job"
    jobs |o--o{ wholes : "continues"
    wholes ||--o{ parts : "job"
    tokens ||--o{ token_repositories : "token"
    repositories ||--o{ token_repositories : "repository"
    tokens |o..o{ actions : "token"
    jobs |o--o{ actions : "job"
    tokens |o..o{ jobs : "payer"
    signs
    accounts
    blocked
    texts
    windows
```

How to read the lines:

| Line | Meaning |
| --- | --- |
| solid | A foreign key. SQLite refuses a row whose counterpart does not exist. |
| dotted | Only the values match, without a foreign key. A row can exist without its counterpart. |
| the end at a table | `\|\|` exactly one, `o\|` or `\|o` none or one, `o{` any number |

The text on a line names the column that makes the link. `repository` always points to `repositories.id`, and `job`
to the job with this `jobs.id`. `comment` is that of `commands.comment` in the same repository, and `payer` and
`token` are `tokens.id`.

The diagram leaves out that `notes` and `told` name their pull request with `repository` and
`number`, as `jobs` does. There is no table of pull requests.

## Queue and commands

```mermaid
erDiagram
    direction LR
    repositories ||--o{ jobs : "repository"
    repositories ||--o| setups : "repository"
    repositories ||--o{ commands : "repository"
    repositories ||--o{ notes : "repository"
    repositories ||--o{ told : "repository"
    commands |o..o{ jobs : "comment"
    repositories {
        INTEGER id PK
        TEXT platform
        INTEGER number
        TEXT name
        TEXT key "or NULL"
        INTEGER first_seen
        INTEGER looked
        TEXT comments_until
        INTEGER installed
        TEXT branch
        TEXT choice
        INTEGER ended
        INTEGER paused
        INTEGER anew
    }
    setups {
        INTEGER repository PK,FK
        TEXT data
    }
    jobs {
        INTEGER id PK
        INTEGER repository FK
        INTEGER number
        TEXT head
        TEXT target
        TEXT title
        TEXT body
        INTEGER requested
        INTEGER force
        INTEGER deep
        TEXT author_group
        INTEGER comment
        TEXT payer
        TEXT way
        TEXT state
        TEXT reason
        INTEGER created
        INTEGER queued
        INTEGER ready
        INTEGER lease
        INTEGER lease_until
        INTEGER crashes
        INTEGER attempts
        INTEGER estimate
        TEXT model
        TEXT marker
        INTEGER batched
        TEXT progress
        TEXT base
        TEXT unread "or NULL"
    }
    commands {
        INTEGER repository PK,FK
        INTEGER comment PK
        INTEGER at
        TEXT command
        TEXT author
    }
    notes {
        INTEGER id PK
        INTEGER repository FK
        INTEGER number
        TEXT text
        INTEGER ready
        INTEGER attempts
    }
    told {
        INTEGER repository PK,FK
        INTEGER number PK
        TEXT text PK
    }
```

- **`repositories`**: the repositories that the service has seen. `number` is that of GitHub and never changes, so everything stays
  with a repository that gets a new name. `platform` is the address, such as `https://github.com`.
  - `name` is the name now, and `key` the same in lower case. `key` is NULL if another repository has taken over the name.
  - `looked` is 1 once the pull requests that were open at the start are left out. `comments_until` is the time up to
    which the comments were read. `installed` is 1 if the GitHub App has access, and `branch` is the default branch.
  - `choice` is what somebody has chosen on the web page: `publish`, `quiet` (active, but nothing is written on GitHub) or empty.
    `ended` is when it was deactivated, `paused` since when it is paused, and `anew` is 1 from the activation until the
    service has looked there.
- **`setups`**: what is known of the settings file of a repository, as JSON, for example its unknown entries.
- **`jobs`**: the queue, and what became of every job.
  - `number` is the pull request, 0 is a review of the whole repository. `head` is the reviewed
    commit, `target` the newest commit of the target branch at that time. `base` is the commit from which on the review has
    seen the change, and `unread` a JSON list of the changed files that it left out. An approval needs both.
  - `requested` is 1 if a person or a program asked for the review, `force` if it goes beyond the soft limits, `deep` if
    it uses the better model. `comment` is the comment with the command, or 0.
  - `payer` is the access token whose budget pays, otherwise empty, and `way` is then `api` or `mcp`.
  - `state` is one of the values below, `reason` explains it. `queued` is the place in the queue, and `ready` the earliest start.
  - `lease` counts up each time a worker takes the job, and `lease_until` is how long it may stay silent. After that, another one
    takes over. `crashes` counts how often that has happened, `attempts` the failures in a row.
  - `estimate` is what is reserved in the limits for the review. `model`, `marker` and `batched` stay the same until its
    end: `marker` is a random text that separates foreign text in the prompts, and `batched` is when it began with the Batch API, or 0.
  - `progress` has the steps and findings that the check on GitHub shows, as JSON.
- **`commands`**: comments whose command is done, so that none is carried out twice. `comment` is the
  ID of the comment on GitHub. `command` and `author` are empty if the command was refused.
- **`notes`**: short answers that wait to be written into a pull request. They are deleted afterwards.
- **`told`**: which notes about a limit a pull request has had since its last review, so that
  none is repeated.

The unique index `one_job_per_commit` allows only one job per `repository`, `number` and `head`,
except for jobs that somebody asked for (`requested = 1`).

| `jobs.state` | Meaning |
| --- | --- |
| `before` | The pull request was open when the service saw the repository first. It is not reviewed by itself. |
| `offered` | Review of a whole repository that nobody has confirmed yet |
| `waiting` | Waits for its start, for the next attempt, for a limit or for the Batch API, see `reason` |
| `running` | Is being reviewed |
| `done` | Finished, the result is in `reviews` |
| `skipped`, `refused` | Not reviewed, see `reason` |
| `superseded` | A newer job replaced it |
| `failed` | Ended with an error, see `reason` |

## Running reviews and cost

```mermaid
erDiagram
    direction LR
    jobs ||--o{ answers : "job"
    jobs ||--o{ requests : "job"
    jobs ||--o{ batches : "job"
    jobs ||--o{ spending : "job"
    tokens |o..o{ batches : "payer"
    tokens |o..o{ spending : "payer"
    answers {
        INTEGER job PK,FK
        INTEGER part PK
        INTEGER step PK
        BLOB data
    }
    requests {
        INTEGER job PK,FK
        INTEGER lease PK
        INTEGER at
        INTEGER most
    }
    batches {
        TEXT batch PK
        INTEGER job FK
        TEXT model
        TEXT payer
        INTEGER most
        INTEGER taken_back
    }
    spending {
        INTEGER at
        INTEGER job FK
        TEXT model
        TEXT payer
        INTEGER cost
        INTEGER input
        INTEGER output
    }
    windows {
        TEXT name PK
        INTEGER began
        INTEGER used
    }
    jobs {
        INTEGER id PK
    }
    tokens {
        TEXT id PK
    }
```

- **`answers`**: what the model has answered, one row per step. After a restart, a review goes on from
  there. `part` is 0 for the review itself, 1 for the guide, 2 for translations, and 10 more than the number of
  the part for a whole repository. They are deleted when the part or the review is finished.
- **`requests`**: requests to the model that are under way, and what each costs at most (`most`). That counts for the hard
  limits until the answer is there.
- **`batches`**: the same for batches whose cost is not known yet. `taken_back` is 1 if nobody needs the answer any more. If the
  model has answered already, it still costs money and is counted.
- **`spending`**: one row per call of the model, with tokens and cost. The limits and the cost on the
  web page come from here. `payer` is the access token for whose budget the cost counts, otherwise empty.
- **`windows`**: the present windows of 5 hours and of a week, with their begin and what was spent in them. A window begins with the
  first request after the one before has ended.

## Results and writing to GitHub

```mermaid
erDiagram
    direction LR
    jobs ||--o| reviews : "job"
    reviews ||--o| posts : "job"
    jobs ||--o| checks : "job"
    commands |o..o{ posts : "comment"
    reviews {
        INTEGER job PK,FK
        INTEGER findings
        TEXT model
        INTEGER lines
        INTEGER at
        BLOB data
        TEXT text
        TEXT settings
    }
    posts {
        INTEGER job PK,FK
        TEXT state
        TEXT reason
        INTEGER ready
        INTEGER attempts
        TEXT guide
        INTEGER new_guide
        INTEGER guide_lease
        INTEGER guide_until
        INTEGER comment
        TEXT verdict
        INTEGER pending
        TEXT conversations "or NULL"
    }
    checks {
        INTEGER job PK,FK
        INTEGER run
        TEXT shown
    }
    jobs {
        INTEGER id PK
    }
    commands {
        INTEGER comment PK
    }
```

- **`reviews`**: the finished review. `data` has the findings as JSON, `text` the review to read, and `findings` is their
  number. `settings` is what the texts on GitHub need of the settings at that time, as JSON, such as the language.
- **`posts`**: reviews that are written to GitHub, into the pull request, or for a whole repository into an
  issue and a draft of an advisory. `state` is `waiting`, `done`,
  `superseded`, `failed` or `skipped` (the service does not write into the repository).
  - `guide` is what the model says about the change, as JSON. Empty means that it was not asked, and `null` that it gave no answer.
    `new_guide` is 1 while it still has to write one. `guide_lease` and `guide_until` are for this what `lease` and
    `lease_until` are for a job.
  - `comment` is the comment with the command to write again, or 0. `verdict` and `pending` are the result and the number of open
    findings. `conversations` holds which conversations are closed, as JSON, or NULL if that is not known.
- **`checks`**: the entry among the checks of a commit. `run` is its ID on GitHub, or 0 if GitHub refused
  it. `shown` is what stands there now, as JSON.

## Whole repositories

```mermaid
erDiagram
    direction LR
    jobs ||--o| wholes : "job"
    jobs |o--o{ wholes : "continues"
    wholes ||--o{ parts : "job"
    wholes {
        INTEGER job PK,FK
        TEXT left_out
        TEXT mark
        INTEGER batch
        INTEGER finish_by
        TEXT ended
        INTEGER continues FK "or NULL"
        INTEGER issue
        TEXT advisory
        TEXT refused
    }
    parts {
        INTEGER job PK,FK
        INTEGER number PK
        INTEGER lines
        TEXT files
        TEXT state
        INTEGER estimate
        INTEGER ready
        INTEGER attempts
        INTEGER price
        BLOB data "or NULL"
    }
    jobs {
        INTEGER id PK
    }
```

- **`wholes`**: one row for every review of a whole repository whose files were counted. `left_out` lists the files that are too
  large. `issue` is the issue with the findings, `advisory` the address of the draft with the
  confidential ones, and `refused` says why there is none. `mark` finds both again on GitHub. `ended` is why
  the review stopped early. `batch` is 1 if it uses the Batch API,
  `finish_by` is when it should be finished, or 0. `continues` is the job whose review ended
  early, if this one only has the parts that were left, or NULL.
- **`parts`**: the parts in which the repository is reviewed. `state` is `open`, `begun`, `done` or `left` (this job does not
  review it any more). `data` is the finished review of a part and NULL until then. `estimate` is the expected cost, and `price` what it
  has cost, as if there were no batches. `ready` and `attempts` belong to the next attempt after a failure.

## Access tokens

```mermaid
erDiagram
    direction LR
    tokens ||--o{ token_repositories : "token"
    repositories ||--o{ token_repositories : "repository"
    tokens |o..o{ actions : "token"
    jobs |o--o{ actions : "job"
    tokens |o..o{ jobs : "payer"
    tokens {
        TEXT id PK
        BLOB hash
        TEXT name
        TEXT creator
        INTEGER creator_number
        INTEGER created
        INTEGER until
        TEXT api
        TEXT mcp
        INTEGER security
        INTEGER everywhere
        INTEGER budget
    }
    token_repositories {
        TEXT token PK,FK
        INTEGER repository PK,FK
    }
    actions {
        TEXT id PK
        TEXT token
        TEXT way
        TEXT name
        INTEGER at
        TEXT state
        TEXT answer
        INTEGER job FK "or NULL"
    }
    jobs {
        INTEGER id PK
    }
    repositories {
        INTEGER id PK
    }
```

- **`tokens`**: the access tokens for the API and the MCP server. `hash` is the SHA-256 of the token, which nobody can read back. `creator` and
  `creator_number` are the person who created it, with the number of their account on GitHub, or 0 for the password. `until` is the
  end. `api` and `mcp` are `none`, `read` or `write`. `security` is 1 if it may read findings that could be security holes,
  `everywhere` if it may see all repositories, and `budget` is the amount per month.
- **`token_repositories`**: the repositories that a token may see, if it is not for all. They are deleted with the token.
- **`actions`**: what programs have asked for over the API or the MCP server, and what has become of it. The program knows
  `id`. `way` is `api` or `mcp`, `name` what it wanted, such as `pause`. `state` is `running`, `done`, `refused` or `failed`, `answer` explains
  it, and `job` is the job it is about, or NULL. A row stays when its token is revoked.

## Tables without links

```mermaid
erDiagram
    direction LR
    accounts {
        TEXT name PK
        INTEGER number
    }
    blocked {
        TEXT name PK
        INTEGER number PK
    }
    signs {
        TEXT name PK
        INTEGER at
    }
    texts {
        TEXT language PK
        TEXT text PK
        TEXT translation
    }
```

- **`accounts`**: for every name in the settings, the number of the GitHub account that first used it here. Nobody else can use this
  name later, see [Sign-in on the web page](installation.md#sign-in-on-the-web-page).
- **`blocked`**: the numbers of the accounts that have used a name in `people.block`. They stay blocked under another name.
- **`signs`**: when the service last looked at GitHub (`poll`), and when it has taken over the data of an earlier version.
- **`texts`**: translations of the fixed texts into languages that are not part of the program.

## Good to know

- **Types:** all tables are `STRICT`, so SQLite enforces the types. Times are milliseconds since 1970 (UTC),
  only `comments_until` is a text as GitHub writes it. Money is in millionths of a dollar. Yes and no are 1 and 0. Where a number
  or a time is missing, 0 stands there.
- **Not in the database:** who is signed in to the web page only stands in the memory of the container `web`. The copies of the repositories
  are in the volume `mirrors`, the lists of known vulnerabilities in `lists`.
- **Updates:** `PRAGMA user_version` holds the schema version. At the start, the service adds the
  missing steps by itself. An older version refuses a newer database, so make a
  [backup](installation.md#good-to-know) before an update.
- **The file `clawdigger.sqlite3`** next to it is from an earlier version, see
  [Update from an earlier version](installation.md#update-from-an-earlier-version).
- **Changes to the schema:** add an entry at the end of `schemas` and never change an old one. Then update
  this page and its German version. `internal/store/docs_test.go` fails if the diagrams do not
  match the database.
