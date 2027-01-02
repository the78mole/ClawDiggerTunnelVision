package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

const github = "https://github.com"

func formerFile(t *testing.T, change string) string {
	t.Helper()
	dump, err := os.ReadFile("testdata/former.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "clawdigger.sqlite3")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	old.SetMaxOpenConns(1)
	if _, err := old.ExecContext(t.Context(), string(dump)+change); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// all rows of a query, without the types that the driver gives.
func all(ctx context.Context, t *testing.T, s *Store, query string) (found []string) {
	t.Helper()
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		t.Fatal(query, err)
	}
	defer rows.Close()
	for rows.Next() {
		var one string
		if err := rows.Scan(&one); err != nil {
			t.Fatal(query, err)
		}
		found = append(found, one)
	}
	return found
}

// @relation(REV-903, REV-013, scope=function)
func TestTakeOver(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Unix(1_800_000_000+6*3600, 0)
	if err := s.KeepInstalled(ctx, github, []platform.Installed{{Number: 8, Name: "other/one"}, {Number: 7, Name: "A/b"}, {Number: 9, Name: "c/off"}}, now); err != nil {
		t.Fatal(err)
	}
	folder, path := t.TempDir(), formerFile(t, `UPDATE posts SET state = 'off' WHERE job = 6;
UPDATE reviews SET data = json_set(data, '$.base', 'b4') WHERE job = 4; UPDATE jobs SET unread = '["x"]', base = 'never' WHERE id = 4; UPDATE jobs SET base = 'b7', unread = '[]' WHERE id = 7;
INSERT INTO jobs (id, repository, number, head, target, title, description, state, created, ready_at) VALUES (8, 'c/off', 9, 'h', 'b', 'T', '', 'done', 1800000000.0, 0), (9, 'A/B', 1, 'h1', 'b', 'T', '', 'done', 1800000000.0, 0);
INSERT INTO spending (at, job, model, input, output, cache_write, cache_read, dollars) VALUES (1800020000.0, 8, 'm', 1, 1, 1, 1, 2.5);
INSERT INTO cancelled_batches (id, job) VALUES ('one', 4); UPDATE jobs SET model = 'm', estimate = 1.5 WHERE id IN (2, 4);
INSERT INTO conversations (job, part, data) VALUES (2, 0, '{"batch": "two"}'), (4, 0, '{"batch": ""}');`)
	for name, text := range map[string]string{"pause-a%2Fb": "", "active-a%2Fb": "quiet", "active-other%2Fone": "publish ended", "active-x%2Fgone": "publish", "active-a%2F%2e%2e": "wrong", "found": "{}", "first-a%2Fb": "",
		"account-mole": "4711", "blocked-bad-one-5": "", "blocked-bad-one-6": "", "new-account-x": "1"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	taken, err := s.TakeOver(ctx, path, folder, github, now)
	if err != nil || !taken.Done || taken.Jobs != 8 || !reflect.DeepEqual(taken.Gone, []string{"x/gone"}) || taken.Dollars < 7.1 || taken.Dollars > 7.11 {
		t.Fatalf("%+v %v", taken, err)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Error("the old file is changed", err)
	}
	for query, want := range map[string][]string{
		"SELECT id || ' ' || number || ' ' || head || ' ' || state || ' ' || reason || ' ' || queued || ' ' || created FROM jobs": {"1 1 h1 before  1 1800000001000", "2 2 h2 waiting  2 1800000002000", "4 4 h4 done  4 1800000004000",
			"5 0 h5 skipped " + notFinished + " 5 1800000000000", "6 0 h6 done  6 1800000000000", "7 7 h7 skipped because 7 1800000007000", "8 9 h done  8 1800000000000", "9 1 h1 done  9 1800000000000"},
		"SELECT requested || deep || force || author_group || comment || model || payer || title || body FROM jobs WHERE id = 4":           {"110maintainers77mTitle äBody"},
		"SELECT job || ' ' || findings || ' ' || lines || ' ' || at || ' ' || text || ' ' || json_extract(data, '$.verdict') FROM reviews": {"4 1 12 1800000050000 text ä open", "6 1 12 1800000050000 text ä open"},
		"SELECT job || state || attempts || guide || comment || verdict || pending || COALESCE(conversations, 'unknown') FROM posts":       {`4done1{"summary":"s"}77open1{"5": true}`, "6skipped000unknown"},
		"SELECT job || ' ' || run || shown FROM checks":                                                              {`4 9{"status": "completed"}`},
		"SELECT id || ' ' || base || ' ' || COALESCE(unread, 'unknown') FROM jobs WHERE id IN (2, 4, 7)":             {"2  unknown", `4 b4 ["x"]`, "7 b7 []"},
		"SELECT batch || ' ' || job || ' ' || model || ' ' || most || ' ' || taken_back FROM batches ORDER BY batch": {"one 4 m 1500000 1", "two 2 m 1500000 1"},
		"SELECT name || ' ' || number FROM accounts":                                                                 {"mole 4711"}, "SELECT name || ' ' || number FROM blocked": {"bad-one 5", "bad-one 6"},
		"SELECT comment || ' ' || at || command || author FROM commands":                                                                       {"77 1800000004000review deepmole"},
		"SELECT number || text FROM notes":                                                                                                     {"2note"},
		"SELECT job || left_out || mark || ended || issue || advisory || batch FROM wholes ORDER BY job":                                       {"5[]m1" + notFinished + "00", `6["big"]m2limit6https://x1`},
		"SELECT job || ' ' || number || state || COALESCE(json_extract(data, '$.verdict'), '') FROM parts ORDER BY job, number":                {"5 1left", "6 1doneopen", "6 2left"},
		"SELECT at || ' ' || job || ' ' || cost || ' ' || input || ' ' || output || payer FROM spending ORDER BY at":                           {"1799308800000 4 3000000 111 2", "1800000000000 4 100000 111 2", "1800003600000 4 1000001 111 2", "1800018000000 6 500000 111 2", "1800020000000 8 2500000 3 1"},
		"SELECT name || began || ' ' || used FROM windows ORDER BY name":                                                                       {"5 hours1800018000000 3000000", "week1800000000000 4100001"},
		"SELECT name || looked || comments_until || choice || (ended > 0) || (paused > 0) || anew || first_seen FROM repositories ORDER BY id": {"other/one0publish1001800021600000", "A/b12027-01-15T08:00:00Zquiet0101791000000000", "c/off00001800000000000"},
	} {
		if found := all(ctx, t, s, query); !reflect.DeepEqual(found, want) {
			t.Errorf("%s:\n%q\n%q", query, found, want)
		}
	}
	// Only once, also if somebody has reviewed something since then.
	if again, err := s.TakeOver(ctx, path, folder, github, now); err != nil || again.Done {
		t.Errorf("%+v %v", again, err)
	}
	// New numbers begin after the old ones.
	if id, _, err := s.Add(ctx, Order{Repository: 1, Number: 1, Head: "n", Ready: now}, now); err != nil || id != 10 {
		t.Error(id, err)
	}
}

func TestTakeOverWithoutAnything(t *testing.T) {
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	begin := func() *Store {
		s, err := Open(ctx, filepath.Join(t.TempDir(), "x.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if err := s.KeepInstalled(ctx, github, []platform.Installed{{Number: 7, Name: "a/b"}}, now); err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := begin()
	if taken, err := s.TakeOver(ctx, filepath.Join(t.TempDir(), "missing"), "/missing", github, now); err != nil || taken.Done {
		t.Errorf("%+v %v", taken, err)
	}
	wrong := t.TempDir()
	if err := os.WriteFile(filepath.Join(wrong, "account-mole"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOver(ctx, formerFile(t, ""), wrong, github, now); err == nil || !strings.Contains(err.Error(), "account-mole") {
		t.Error("a name without its account", err)
	}
	// A half never stays: whatever is wrong, nothing is taken over.
	for name, one := range map[string]struct{ change, want string }{
		"other version": {"PRAGMA user_version = 14;", "version 14"}, "broken review": {"UPDATE reviews SET data = 'x';", "malformed JSON"}, "absurd cost": {"UPDATE spending SET dollars = -1;", "costs"},
	} {
		if taken, err := s.TakeOver(ctx, formerFile(t, one.change), "/missing", github, now); err == nil || !strings.Contains(err.Error(), one.want) || taken.Done {
			t.Errorf("%s: %+v %v", name, taken, err)
		}
		if found := all(ctx, t, s, "SELECT (SELECT COUNT(*) FROM jobs) || (SELECT COUNT(*) FROM spending) || (SELECT SUM(looked) FROM repositories)"); found[0] != "000" {
			t.Error(name, found)
		}
	}
	if _, _, err := s.Add(ctx, Order{Repository: 1, Number: 1, Head: "n", Ready: now}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOver(ctx, formerFile(t, ""), "/missing", github, now); err == nil || !strings.Contains(err.Error(), "already") {
		t.Error(err)
	}
}
