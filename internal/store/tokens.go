package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Token of a program, without its secret.
//
// @relation(REV-095, scope=class)
type Token struct {
	ID            string
	Name          string
	Creator       string
	CreatorNumber int64 // of the account on the platform, 0: signed in with the password
	Created       time.Time
	Until         time.Time
	Rights
}

// Rights of a token.
type Rights struct {
	API          string // none, read or write
	MCP          string
	Security     bool    // also findings that could be security holes
	Everywhere   bool    // all repositories, also those that come later
	Repositories []int64 // otherwise these
	Budget       Money   // per month, for what it asks for
}

// AddToken with the hash of its secret.
func (s *Store) AddToken(ctx context.Context, token Token, hash [32]byte) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO tokens (id, hash, name, creator, creator_number, created, until, api, mcp, security, everywhere, budget) "+
			"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", token.ID, hash[:], token.Name, token.Creator, token.CreatorNumber, millis(token.Created),
			millis(token.Until), token.API, token.MCP, token.Security, token.Everywhere, token.Budget); err != nil {
			return err
		}
		return setRepositories(ctx, tx, token.ID, token.Rights)
	})
}

// ChangeToken gives a token another name and other rights, which hold from the next request on. ErrUnknown: it was revoked.
func (s *Store) ChangeToken(ctx context.Context, id, name string, rights Rights) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE tokens SET name = ?, api = ?, mcp = ?, security = ?, everywhere = ?, budget = ? WHERE id = ?",
			name, rights.API, rights.MCP, rights.Security, rights.Everywhere, rights.Budget, id)
		if err := changed(result, err, ErrUnknown); err != nil {
			return err
		}
		return setRepositories(ctx, tx, id, rights)
	})
}

func setRepositories(ctx context.Context, tx *sql.Tx, token string, rights Rights) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM token_repositories WHERE token = ?", token); err != nil || rights.Everywhere {
		return err
	}
	for _, one := range rights.Repositories {
		if _, err := tx.ExecContext(ctx, "INSERT INTO token_repositories (token, repository) VALUES (?, ?) ON CONFLICT DO NOTHING", token, one); err != nil {
			return err
		}
	}
	return nil
}

// RevokeToken for ever. What it has asked for does not begin any more.
func (s *Store) RevokeToken(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM tokens WHERE id = ?", id)
	return err
}

const tokenColumns = "SELECT id, hash, name, creator, creator_number, created, until, api, mcp, security, everywhere, budget FROM tokens WHERE "

func (s *Store) tokens(ctx context.Context, which string, values ...any) (found []Token, hashes [][]byte, err error) {
	// "which" is one of the texts in this file, never something from outside.
	rows, err := s.db.QueryContext(ctx, tokenColumns+which, values...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one Token
		var hash []byte
		var created, until int64
		if err := rows.Scan(&one.ID, &hash, &one.Name, &one.Creator, &one.CreatorNumber, &created, &until, &one.API, &one.MCP, &one.Security,
			&one.Everywhere, &one.Budget); err != nil {
			return nil, nil, err
		}
		one.Created, one.Until = time.UnixMilli(created), time.UnixMilli(until)
		found, hashes = append(found, one), append(hashes, hash)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, err
	}
	for i := range found {
		if found[i].Repositories, err = s.numbers(ctx, "SELECT repository FROM token_repositories WHERE token = ? ORDER BY repository", found[i].ID); err != nil {
			return nil, nil, err
		}
	}
	return found, hashes, nil
}

func (s *Store) numbers(ctx context.Context, query string, values ...any) (found []int64, err error) {
	rows, err := s.db.QueryContext(ctx, query, values...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var one int64
		if err := rows.Scan(&one); err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

// Token with the hash of its secret, or ErrUnknown.
func (s *Store) Token(ctx context.Context, id string) (Token, []byte, error) {
	found, hashes, err := s.tokens(ctx, "id = ?", id)
	if err != nil {
		return Token{}, nil, err
	}
	if len(found) == 0 {
		return Token{}, nil, ErrUnknown
	}
	return found[0], hashes[0], nil
}

// TokensOf a person, the newest first. @relation(REV-098, scope=function)
//
// An account can change its name, and somebody else can then take the old one. So the
// name only counts for those without a number.
func (s *Store) TokensOf(ctx context.Context, creator string, number int64) ([]Token, error) {
	found, _, err := s.tokens(ctx, "creator_number = ?1 AND (?1 <> 0 OR creator = ?2) ORDER BY created DESC, id", number, creator)
	return found, err
}

// Action that a program has asked for.
type Action struct {
	ID     string
	Token  string
	Way    string // api or mcp
	Name   string
	State  string // running, done, refused or failed
	Answer string
	Job    int64 // 0: it is not about one
}

// BeginAction keeps that a token has asked for something.
func (s *Store) BeginAction(ctx context.Context, action Action, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO actions (id, token, way, name, at) VALUES (?, ?, ?, ?, ?)", action.ID, action.Token, action.Way, action.Name, millis(now))
	return err
}

// FinishAction with a result, once.
func (s *Store) FinishAction(ctx context.Context, action Action) error {
	result, err := s.db.ExecContext(ctx, "UPDATE actions SET state = ?, answer = ?, job = NULLIF(?, 0) WHERE id = ? AND state = 'running'",
		action.State, action.Answer, action.Job, action.ID)
	return changed(result, err, ErrUnknown)
}

// Action of this token, or ErrUnknown.
func (s *Store) Action(ctx context.Context, id, token string) (found Action, err error) {
	return s.action(ctx, "id = ? AND token = ?", id, token)
}

func (s *Store) action(ctx context.Context, which string, values ...any) (found Action, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT id, token, way, name, state, answer, COALESCE(job, 0) FROM actions WHERE "+which, values...).
		Scan(&found.ID, &found.Token, &found.Way, &found.Name, &found.State, &found.Answer, &found.Job)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrUnknown
	}
	return found, err
}
