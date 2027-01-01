# Database

Deutsche Fassung: [database_de.md](database_de.md)

The service remembers everything in one SQLite file, `clawdigger.sqlite3` in the volume `data`.
This page shows its 18 tables in schema version 15 and how they belong together. The
definition is in [`clawdigger/store.py`](../clawdigger/store.py).

## Overview

Almost everything belongs to a job. A job is one review of one state of a pull request, or of
a whole repository.

```mermaid
erDiagram
    direction LR
    repositories |o..o{ jobs : "repository"
    repositories |o..o{ commands : "repository"
    repositories |o..o{ notes : "repository"
    repositories |o..o{ told : "repository"
    commands |o..o{ jobs : "comment"
    jobs |o..o{ actions : "job"
    commands |o..o{ posts : "comment"
    commands |o..o{ spending : "comment"
    jobs ||--o{ answers : "job"
    jobs ||--o{ conversations : "job"
    jobs ||--o| progress : "job"
    jobs ||--o{ cancelled_batches : "job"
    jobs ||--o{ spending : "job"
    jobs ||--o| reviews : "job"
    jobs ||--o| posts : "job"
    jobs ||--o| checks : "job"
    jobs ||--o| whole_reviews : "job"
    jobs ||--o{ whole_reviews : "continues"
    jobs ||--o{ parts : "job"
    signs_of_life
    texts
```

How to read the lines:

| Line | Meaning |
| --- | --- |
| solid | A foreign key. SQLite refuses a row without its job. |
| dotted | Only the values match, without a foreign key. A row can exist without its counterpart. |
| the end at a table | `\|\|` exactly one, `o\|` none or one, `o{` any number |

The text on a line names the column that makes the link. `job` always points to `jobs.id`,
`repository` to `repositories.name` and `comment` to `commands.comment`.

The diagram leaves out that `notes` and `told` name their pull request with `repository` and
`number`, as `jobs` does. There is no table of pull requests.

## Queue and commands

```mermaid
erDiagram
    direction LR
    repositories |o..o{ jobs : "repository"
    repositories |o..o{ commands : "repository"
    repositories |o..o{ notes : "repository"
    repositories |o..o{ told : "repository"
    commands |o..o{ jobs : "comment"
    jobs |o..o{ actions : "job"
    repositories {
        TEXT name PK
        REAL first_seen
        TEXT comments_until
    }
    jobs {
        INTEGER id PK
        TEXT repository
        INTEGER number
        TEXT head
        TEXT target
        TEXT title
        TEXT description
        INTEGER requested
        INTEGER force
        TEXT state
        TEXT reason
        REAL created
        REAL ready_at
        INTEGER attempts
        TEXT model
        TEXT author_group
        TEXT marker
        REAL estimate
        REAL batch_since "or NULL"
        INTEGER deep
        INTEGER comment "or NULL"
        TEXT base
        TEXT unread "or NULL"
        TEXT token
    }
    commands {
        INTEGER comment PK
        TEXT repository
        REAL at
        TEXT command
        TEXT author
    }
    notes {
        INTEGER id PK
        TEXT repository
        INTEGER number
        TEXT text
        REAL ready_at
        INTEGER attempts
    }
    told {
        TEXT repository PK
        INTEGER number PK
        TEXT kind PK
    }
    actions {
        INTEGER number PK
        TEXT id
        TEXT token
        TEXT way
        REAL at
        TEXT state
        TEXT answer
        INTEGER job "or NULL"
    }
```

- **`repositories`**: the repositories that the service has seen. `comments_until` is the time up to
  which their comments were read.
- **`jobs`**: the queue, and what became of every job.
  - `number` is the pull request, 0 is a review of the whole repository. `head` is the reviewed
    commit, `target` the newest commit of the target branch at that time. `base` is where the change
    begins, but only if not a single file was new since the last review, which then also holds for `head`.
    `unread` is a JSON list of the changed files that the review left out because of `ignore`.
  - `requested` is 1 if a person asked for the review, `force` if it goes beyond the limits, `deep` if
    it uses the better model. `comment` is the comment with the command, if there was one.
  - `state` is one of the values below, `reason` explains it. `ready_at` is the earliest start.
  - `marker` is a random text that separates foreign text in the prompts. `batch_since` is set if the
    review uses the Batch API.
  `token` is the number of the access token whose budget pays, otherwise empty.
- **`commands`**: comments whose command is done, so that none is carried out twice. `comment` is the
  ID of the comment on GitHub. For a review started on the web page it is the negative ID of the job. `command` and `author` are empty if the command was refused, or is
  older than these columns.
- **`notes`**: short answers that wait to be written into a pull request. They are deleted afterwards.
- **`actions`**: what programs have asked for over the API or the MCP server, and what has become of it. The program knows
  `id`. `token` is the number of its access token, `way` is `api` or `mcp`, and `job` the job it is about. A review that starts this way has a negative
  number made of `number` in `commands`, below all those from the web page.
- **`told`**: which notes about a limit a pull request has had since its last review, so that
  none is repeated.

The unique index `one_job_per_commit` allows only one job per `repository`, `number` and `head`,
except for jobs that a person asked for (`requested = 1`).

| `jobs.state` | Meaning |
| --- | --- |
| `before` | The pull request was open when the service saw the repository first. It is not reviewed by itself. |
| `offered` | Review of a whole repository that nobody has confirmed yet |
| `waiting` | Waits for its start or for the next attempt |
| `running` | Is being reviewed |
| `batch` | Waits for the Batch API |
| `done` | Finished, the result is in `reviews` |
| `skipped`, `refused` | Not reviewed, see `reason` |
| `superseded` | A newer job replaced it |
| `failed` | Ended with an error, see `reason` |

## Reviews and cost

```mermaid
erDiagram
    direction LR
    jobs ||--o{ answers : "job"
    jobs ||--o{ conversations : "job"
    jobs ||--o| progress : "job"
    jobs ||--o{ cancelled_batches : "job"
    jobs ||--o| reviews : "job"
    jobs ||--o{ spending : "job"
    commands |o..o{ spending : "comment"
    answers {
        INTEGER job PK,FK
        INTEGER part PK
        INTEGER step PK
        TEXT data
        TEXT usage
    }
    conversations {
        INTEGER job PK,FK
        INTEGER part PK
        TEXT data
    }
    progress {
        INTEGER job PK,FK
        TEXT data
    }
    cancelled_batches {
        TEXT id PK
        INTEGER job FK
    }
    reviews {
        INTEGER job PK,FK
        REAL at
        TEXT model
        INTEGER lines
        REAL dollars
        TEXT data
        TEXT text
    }
    spending {
        REAL at
        INTEGER job FK
        TEXT model
        INTEGER input
        INTEGER output
        INTEGER cache_write
        INTEGER cache_read
        REAL dollars
        INTEGER comment "or NULL"
        TEXT token
    }
    jobs {
        INTEGER id PK
    }
    commands {
        INTEGER comment PK
    }
```

- **`answers`**: finished steps of a review that is under way. After a restart it goes on from
  there. They are deleted when the review is finished. `part` is the part of a whole repository
  that waits for the Batch API, and 0 for everything else.
- **`conversations`**: the unfinished step of a review or of such a part, as JSON.
- **`progress`**: the steps and findings that the check on GitHub shows, as JSON.
- **`cancelled_batches`**: batches that were taken back. If the model has answered already, the answer
  still costs money and is counted.
- **`reviews`**: the finished review. `data` has the findings as JSON, `text` the review to read.
- **`spending`**: one row per call of the model, with tokens and dollars. The limits and the cost on the
  web page come from here. `comment` is the command that the cost counts for, and NULL if there was none. `token`
  is the access token for whose budget the cost counts, otherwise empty.

## Writing to GitHub

```mermaid
erDiagram
    direction LR
    jobs ||--o| posts : "job"
    jobs ||--o| checks : "job"
    commands |o..o{ posts : "comment"
    posts {
        INTEGER job PK,FK
        TEXT state
        TEXT reason
        REAL ready_at
        INTEGER attempts
        TEXT guide "or NULL"
        TEXT verdict
        INTEGER pending
        INTEGER comment "or NULL"
        TEXT conversations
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

- **`posts`**: reviews that are written to GitHub, into the pull request, or for a whole repository into an
  issue and a draft of an advisory. `state` is `waiting`, `done`,
  `superseded`, `failed` or `off` (the repository is not in the setting `publish`). `guide` is what the
  model says about the change, `verdict` and `pending` are the result and the number of open
  findings. `conversations` holds which conversations are closed, as JSON. It has nothing to do with
  the table of the same name.
- **`checks`**: the entry among the checks of a commit. `run` is its ID on GitHub, or 0 if GitHub refused
  it. `shown` is what stands there now, as JSON.

## Whole repositories

```mermaid
erDiagram
    direction LR
    jobs ||--o| whole_reviews : "job"
    jobs ||--o{ whole_reviews : "continues"
    jobs ||--o{ parts : "job"
    whole_reviews {
        INTEGER job PK,FK
        TEXT left_out
        INTEGER issue
        TEXT advisory
        TEXT refused
        TEXT mark
        TEXT ended
        INTEGER batch
        REAL finish_by "or NULL"
        INTEGER continues FK "or NULL"
    }
    parts {
        INTEGER job PK,FK
        INTEGER number PK
        INTEGER lines
        TEXT files
        INTEGER skipped
        TEXT data "or NULL"
        INTEGER begun
        REAL ready_at
        INTEGER attempts
    }
    jobs {
        INTEGER id PK
    }
```

- **`whole_reviews`**: one row for every offered review of a whole repository. A job with
  `number = 0` has none if its order failed before that. `left_out` lists the files that are too
  large. `issue` is the issue with the findings, `advisory` the address of the draft with the
  confidential ones, and `refused` says why there is none. `mark` finds both again on GitHub. `ended` is why
  the review stopped early. `batch` is 1 if it uses the Batch API,
  `finish_by` is when it should be finished, or NULL. `continues` is the job whose review ended
  early, if this one only has the parts that were left, or NULL.
- **`parts`**: the parts in which the repository is reviewed. `data` is the finished review of a part and
  NULL until then. With the Batch API, several parts are reviewed at the same time: `begun` marks
  them, `ready_at` and `attempts` belong to the next attempt after a failure.

## Tables without links

```mermaid
erDiagram
    direction LR
    signs_of_life {
        TEXT name PK
        REAL at
    }
    texts {
        TEXT language PK
        TEXT text PK
        TEXT translation
    }
```

- **`signs_of_life`**: when the service last looked at GitHub (`poll`) and at its queue (`work`).
- **`texts`**: translations of the fixed texts into languages that are not part of the program.

## Good to know

- **Types:** all tables are `STRICT`, so SQLite enforces the types. Times are seconds since 1970 (UTC),
  only `comments_until` is a text as GitHub writes it. Yes and no are 1 and 0.
- **Not in the database:** paused repositories and orders from the web page that still wait are small files in a folder of
  their own, because the web page can only read the database.
- **Updates:** `PRAGMA user_version` holds the schema version. At the start, the service adds the
  missing steps by itself. An older version refuses a newer database, so make a
  [backup](installation.md#good-to-know) before an update.
- **Changes to the schema:** add an entry at the end of `_SCHEMAS` and never change an old one. Then update
  this page and its German version. `tests/test_database_docs.py` fails if the diagrams do not
  match the database.
