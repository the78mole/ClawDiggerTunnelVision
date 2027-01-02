// Package store keeps everything that the coordinator remembers, in one SQLite file.
//
// Several workers can use it at the same time, also from several processes. What belongs together happens in one
// transaction, so two of them never get the same job or the same rest of a limit.
//
// @relation(REV-021, scope=file)
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"time"

	"modernc.org/sqlite" // the driver "sqlite", in Go alone
)

// Each entry leads from one version of the database to the next.
var schemas = []string{`
-- "number" is that of the repository on its platform, such as https://github.com, and never changes. Two platforms can
-- use the same one. Somebody else can take over a name that has become free, and must not get what belongs to the
-- earlier repository. Then that one has no name here any more.
CREATE TABLE repositories (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    platform TEXT NOT NULL CHECK (platform <> ''),
    number INTEGER NOT NULL CHECK (number > 0),
    name TEXT NOT NULL,
    key TEXT, -- the name in lower case, NULL: another repository has it now
    first_seen INTEGER NOT NULL,
    looked INTEGER NOT NULL DEFAULT 0, -- whether the pull requests that were open at the start are left out already
    comments_until TEXT NOT NULL DEFAULT '', -- time of the last comment that was read, as the platform writes it
    installed INTEGER NOT NULL DEFAULT 0, -- whether this service has access to it
    branch TEXT NOT NULL DEFAULT '', -- the default one
    -- What a person has chosen. Those of the settings file are always active, and can only be paused here.
    choice TEXT NOT NULL DEFAULT '' CHECK (choice IN ('', 'publish', 'quiet')),
    ended INTEGER NOT NULL DEFAULT 0, -- when somebody has deactivated it, 0: it is active if there is a choice
    paused INTEGER NOT NULL DEFAULT 0, -- since when, 0: it is not
    anew INTEGER NOT NULL DEFAULT 0, -- was activated, and nobody has looked at it since
    UNIQUE (platform, number),
    UNIQUE (platform, key)
) STRICT;
-- When the parts of the service have last worked, so that somebody notices if they are stuck.
CREATE TABLE signs (name TEXT PRIMARY KEY, at INTEGER NOT NULL) STRICT, WITHOUT ROWID;
-- Times are milliseconds since 1970, and money is in millionths of a dollar.
CREATE TABLE jobs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    repository INTEGER NOT NULL REFERENCES repositories (id),
    number INTEGER NOT NULL CHECK (number >= 0), -- 0: the whole repository
    head TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '', -- newest commit of the target branch when the job was added
    title TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    requested INTEGER NOT NULL DEFAULT 0, -- by a person, so the same commit can be reviewed again
    force INTEGER NOT NULL DEFAULT 0,
    deep INTEGER NOT NULL DEFAULT 0,
    author_group TEXT NOT NULL DEFAULT '',
    comment INTEGER NOT NULL DEFAULT 0, -- the one with the command, 0: there is none
    payer TEXT NOT NULL DEFAULT '', -- whose own budget pays besides the limits, such as an access token. Empty: nobody's
    way TEXT NOT NULL DEFAULT '', -- on which the payer has ordered it, such as "api"
    state TEXT NOT NULL CHECK (state IN ('waiting', 'running', 'done', 'skipped', 'refused', 'superseded', 'failed',
        'before', -- was open before the service started
        'offered')), -- the estimate for a whole repository is there, and nobody has confirmed it yet
    reason TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL,
    queued INTEGER NOT NULL UNIQUE, -- counts up, also if a job waits again because its commit has come back
    ready INTEGER NOT NULL,
    -- Who works on it, and until when without a sign of life. "lease" counts up, so that a worker that was given up
    -- cannot write anything any more.
    lease INTEGER NOT NULL DEFAULT 0,
    lease_until INTEGER NOT NULL DEFAULT 0,
    crashes INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0, -- that have failed one after the other
    -- Of the whole review, 0: nothing is reserved. Of a whole repository, only what is spent and the parts that have begun.
    estimate INTEGER NOT NULL DEFAULT 0 CHECK (estimate >= 0),
    -- What stays the same from the beginning to the end of a review, also if the settings change. Otherwise its answers so
    -- far would not fit any more. "marker" separates text of strangers in the requests, and "batched" is when it has begun
    -- with batches, 0: without.
    model TEXT NOT NULL DEFAULT '',
    marker TEXT NOT NULL DEFAULT '',
    batched INTEGER NOT NULL DEFAULT 0,
    progress TEXT NOT NULL DEFAULT '', -- for people, as JSON
    -- What an approval has to know: from which commit on a review has seen the change of this commit, and which of its
    -- files it does not read, as JSON. NULL: that is not known, and then there is no approval.
    base TEXT NOT NULL DEFAULT '',
    unread TEXT
) STRICT;
-- The same state of a pull request is reviewed twice only on request.
CREATE UNIQUE INDEX one_job_per_commit ON jobs (repository, number, head) WHERE requested = 0;
CREATE INDEX open_jobs ON jobs (state, ready) WHERE state IN ('waiting', 'running');
CREATE INDEX jobs_of_a_pull ON jobs (repository, number, state);
CREATE TABLE reviews (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    findings INTEGER NOT NULL CHECK (findings >= 0),
    model TEXT NOT NULL,
    lines INTEGER NOT NULL CHECK (lines >= 0),
    at INTEGER NOT NULL,
    data BLOB NOT NULL,
    text TEXT NOT NULL, -- for people
    settings TEXT NOT NULL -- what its texts on the platform need of the settings then, as JSON
) STRICT;
-- Reviews that wait to be written to the platform, or stand there. "verdict" and "pending" are as they stand there, and
-- "conversations" says for every comment with a finding whether its conversation was closed then, as JSON.
CREATE TABLE posts (
    job INTEGER PRIMARY KEY REFERENCES reviews (job),
    state TEXT NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'done', 'skipped', 'superseded', 'failed')),
    reason TEXT NOT NULL DEFAULT '',
    ready INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    guide TEXT NOT NULL DEFAULT '', -- of the model, as JSON. Empty: it was not asked, "null": it gave no answer
    new_guide INTEGER NOT NULL DEFAULT 0, -- the model still has to write one, and the result waits for it
    -- Who asks for it, as for a job. This has numbers of its own, because the job is over.
    guide_lease INTEGER NOT NULL DEFAULT 0,
    guide_until INTEGER NOT NULL DEFAULT 0,
    comment INTEGER NOT NULL DEFAULT 0,
    verdict TEXT NOT NULL DEFAULT '',
    pending INTEGER NOT NULL DEFAULT 0,
    conversations TEXT
) STRICT;
-- Entries among the checks of a commit. "run" is the number on the platform, 0: it refused one, and there is none.
CREATE TABLE checks (job INTEGER PRIMARY KEY REFERENCES jobs (id), run INTEGER NOT NULL, shown TEXT NOT NULL) STRICT;
-- Comments whose command was carried out or refused. Two platforms can use the same number.
CREATE TABLE commands (
    repository INTEGER NOT NULL REFERENCES repositories (id),
    comment INTEGER NOT NULL,
    at INTEGER NOT NULL,
    command TEXT NOT NULL, -- empty: it was refused
    author TEXT NOT NULL,
    PRIMARY KEY (repository, comment)
) STRICT, WITHOUT ROWID;
-- Short answers that wait to be written into a pull request.
CREATE TABLE notes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    repository INTEGER NOT NULL REFERENCES repositories (id),
    number INTEGER NOT NULL,
    text TEXT NOT NULL,
    ready INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0
) STRICT;
-- What is known of the settings file of a repository, as JSON.
CREATE TABLE setups (repository INTEGER PRIMARY KEY REFERENCES repositories (id), data TEXT NOT NULL) STRICT;
-- What a pull request was told about limits. The next push meets the same limit, which is not told again.
CREATE TABLE told (
    repository INTEGER NOT NULL REFERENCES repositories (id),
    number INTEGER NOT NULL,
    text TEXT NOT NULL,
    PRIMARY KEY (repository, number, text)
) STRICT, WITHOUT ROWID;
-- On the platform, somebody else can take a name after its owner has changed it. The number never changes. So for every name
-- of the settings, this has the number of the account that first used it here.
CREATE TABLE accounts (name TEXT PRIMARY KEY, number INTEGER NOT NULL CHECK (number > 0)) STRICT, WITHOUT ROWID;
-- Several accounts can use a blocked name one after the other. All of them stay blocked.
CREATE TABLE blocked (name TEXT NOT NULL, number INTEGER NOT NULL, PRIMARY KEY (name, number)) STRICT, WITHOUT ROWID;
-- Access tokens of programs. Nobody can see one again, because this only has its SHA-256. Its secret has 256 random bits, so
-- it needs no salt and no slow function.
CREATE TABLE tokens (
    id TEXT PRIMARY KEY,
    hash BLOB NOT NULL CHECK (length(hash) = 32),
    name TEXT NOT NULL,
    creator TEXT NOT NULL,
    creator_number INTEGER NOT NULL, -- of the account on the platform, 0: signed in with the password
    created INTEGER NOT NULL,
    until INTEGER NOT NULL,
    api TEXT NOT NULL CHECK (api IN ('none', 'read', 'write')),
    mcp TEXT NOT NULL CHECK (mcp IN ('none', 'read', 'write')),
    security INTEGER NOT NULL, -- also findings that could be security holes
    everywhere INTEGER NOT NULL, -- all repositories, also those that come later
    budget INTEGER NOT NULL CHECK (budget >= 0) -- per month, for what it asks for
) STRICT, WITHOUT ROWID;
-- By number, so that a token does not get what takes over the name of a repository.
CREATE TABLE token_repositories (
    token TEXT NOT NULL REFERENCES tokens (id) ON DELETE CASCADE,
    repository INTEGER NOT NULL REFERENCES repositories (id),
    PRIMARY KEY (token, repository)
) STRICT, WITHOUT ROWID;
-- What programs have asked for. The token can be gone, so this does not refer to it.
CREATE TABLE actions (
    id TEXT PRIMARY KEY,
    token TEXT NOT NULL,
    way TEXT NOT NULL CHECK (way IN ('api', 'mcp')),
    name TEXT NOT NULL,
    at INTEGER NOT NULL,
    state TEXT NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'done', 'refused', 'failed')),
    answer TEXT NOT NULL DEFAULT '',
    job INTEGER REFERENCES jobs (id)
) STRICT, WITHOUT ROWID;
CREATE INDEX actions_of_a_job ON actions (job) WHERE job IS NOT NULL;
-- Fixed texts in languages that are not part of the program. "text" is the English one.
CREATE TABLE texts (
    language TEXT NOT NULL,
    text TEXT NOT NULL,
    translation TEXT NOT NULL,
    PRIMARY KEY (language, text)
) STRICT, WITHOUT ROWID;
-- Reviews of whole repositories, from the moment when their files are counted. They are jobs with the number 0.
CREATE TABLE wholes (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    left_out TEXT NOT NULL, -- files that are too large, as JSON
    mark TEXT NOT NULL, -- random, finds the issue and the draft on the platform
    batch INTEGER NOT NULL DEFAULT 0, -- half the price, with up to 8 parts side by side
    finish_by INTEGER NOT NULL DEFAULT 0, -- 0: whenever the batches are
    ended TEXT NOT NULL DEFAULT '', -- why no other part begins
    continues INTEGER REFERENCES jobs (id), -- the job that has reviewed the other parts
    issue INTEGER NOT NULL DEFAULT 0, -- number on the platform, 0: there is none
    advisory TEXT NOT NULL DEFAULT '', -- address of the private draft with the confidential findings
    refused TEXT NOT NULL DEFAULT '' -- why there is none
) STRICT;
CREATE TABLE parts (
    job INTEGER NOT NULL REFERENCES wholes (job),
    number INTEGER NOT NULL CHECK (number > 0),
    lines INTEGER NOT NULL,
    files TEXT NOT NULL, -- as JSON
    state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'begun', 'done', 'left')), -- left: never reviewed
    estimate INTEGER NOT NULL CHECK (estimate >= 0),
    ready INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0, -- that have failed
    price INTEGER NOT NULL DEFAULT 0, -- what it has cost, as if there were no batches
    data BLOB, -- its result
    PRIMARY KEY (job, number)
) STRICT, WITHOUT ROWID;
CREATE TABLE answers (
    job INTEGER NOT NULL REFERENCES jobs (id),
    part INTEGER NOT NULL,
    step INTEGER NOT NULL,
    data BLOB NOT NULL,
    PRIMARY KEY (job, part, step)
) STRICT, WITHOUT ROWID;
-- Batches whose cost is not known yet, and what each costs at most. That counts for the limits until then. The model can
-- answer also if the batch was taken back, or if its job has ended, and then it costs money all the same.
CREATE TABLE batches (
    batch TEXT PRIMARY KEY,
    job INTEGER NOT NULL REFERENCES jobs (id),
    model TEXT NOT NULL,
    payer TEXT NOT NULL,
    most INTEGER NOT NULL CHECK (most > 0),
    taken_back INTEGER NOT NULL DEFAULT 0
) STRICT, WITHOUT ROWID;
-- What requests to the model cost at most that are under way. Each belongs to a lease, because one of a worker that has
-- lost its job can still be answered, and then costs money.
CREATE TABLE requests (
    job INTEGER NOT NULL REFERENCES jobs (id),
    lease INTEGER NOT NULL,
    at INTEGER NOT NULL,
    most INTEGER NOT NULL CHECK (most > 0),
    PRIMARY KEY (job, lease)
) STRICT, WITHOUT ROWID;
CREATE TABLE spending (
    at INTEGER NOT NULL,
    job INTEGER NOT NULL REFERENCES jobs (id),
    model TEXT NOT NULL,
    payer TEXT NOT NULL, -- of the job at that time. Somebody else can take it over, and only pays from then on
    cost INTEGER NOT NULL CHECK (cost >= 0),
    input INTEGER NOT NULL DEFAULT 0, -- tokens, also those from the cache
    output INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX spending_by_time ON spending (at, cost);
CREATE INDEX spending_by_job ON spending (job, at, cost);
CREATE INDEX jobs_of_a_payer ON jobs (payer) WHERE payer <> '';
-- The windows that begin with the first request after the one before has ended. So nobody has to read all spending.
CREATE TABLE windows (name TEXT PRIMARY KEY, began INTEGER NOT NULL, used INTEGER NOT NULL) STRICT;
`}

// Errors that callers can act on.
var (
	ErrLeaseLost = errors.New("another worker has this job now")
	ErrUnknown   = errors.New("this does not exist")
	ErrNewer     = errors.New("the database was written by a newer version")
)

// Store is safe for several goroutines.
type Store struct {
	db   *sql.DB
	path string
}

const (
	patience = 20 * time.Second
	busy     = 5 // SQLITE_BUSY, without the details in the upper bits
)

// Open creates the file if there is none. Only its owner can read it.
func Open(ctx context.Context, path string) (*Store, error) {
	// First, because SQLite would create it with other rights, and gives its helper files the same ones.
	// Only if it is new: closing the file would end the locks that other connections of this process have on it.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		err = file.Close()
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	// "immediate": a transaction gets the right to write at its begin, so what it has read stays true until its end.
	options := url.Values{"_txlock": {"immediate"}, "_pragma": {fmt.Sprintf("busy_timeout(%d)", patience.Milliseconds()), "journal_mode(WAL)",
		"foreign_keys(ON)", "synchronous(FULL)"}}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: url.PathEscape(path), RawQuery: options.Encode()}).String())
	if err != nil {
		return nil, err
	}
	s := &Store{db, path}
	if err := s.prepare(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), db.Close())
	}
	return s, nil
}

// prepare a new database, or one of an earlier version. SQLite does not obey busy_timeout while somebody else is switching a new one
// to WAL, so this waits itself: https://www.sqlite.org/c3ref/busy_handler.html
func (s *Store) prepare(ctx context.Context) error {
	within, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for {
		err := s.write(ctx, migrate)
		var of *sqlite.Error
		if !errors.As(err, &of) || of.Code()&0xff != busy {
			return err
		}
		select {
		case <-within.Done():
			return err
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Close ends all connections.
func (s *Store) Close() error { return s.db.Close() }

func migrate(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(schemas) {
		return ErrNewer
	}
	for _, schema := range schemas[version:] {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(schemas)))
	return err
}

// write does everything or nothing.
func (s *Store) write(ctx context.Context, work func(context.Context, *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := work(ctx, tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// changed is an error if a statement did not change exactly one row.
func changed(result sql.Result, err, none error) error {
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count != 1 {
		return none
	}
	return nil
}

func millis(at time.Time) int64 { return at.UnixMilli() }
