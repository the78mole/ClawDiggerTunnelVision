package keys

// @relation(REV-019, scope=file)

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/run"
)

// The client of GitHub has to be able to use it.
var _ github.Tokens = (*Broker)(nil)

func start(t *testing.T, status int, text string) (*Broker, *[]string) {
	t.Helper()
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	path := filepath.Join(t.TempDir(), "s")
	listener, err := run.ListenPrivate(path)
	if err != nil {
		t.Fatal(err)
	}
	asked := &[]string{}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*asked = append(*asked, r.Method+" "+r.URL.Path+" "+string(body))
		w.WriteHeader(status)
		fmt.Fprint(w, text)
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return New(path), asked
}

func TestQuestions(t *testing.T) {
	ctx := context.Background()
	b, asked := start(t, 200, `{"token": "ghs_x", "name": "digger[bot]", "repositories": {"a/b": "main"}}`)
	token, err1 := b.Token(ctx, "a/b", "read")
	name, err2 := b.Name(ctx)
	all, err3 := b.Installed(ctx)
	if token != "ghs_x" || name != "digger[bot]" || all["a/b"] != "main" || err1 != nil || err2 != nil || err3 != nil {
		t.Error(name, all, err1, err2, err3)
	}
	if _, err := b.Fresh().Token(ctx, "a/b", "read"); err != nil || (*asked)[3] != `POST /v1/token {"fresh":true,"purpose":"read","repository":"a/b"}` {
		t.Error(*asked, err)
	}
	*asked = (*asked)[:3]
	want := []string{`POST /v1/token {"purpose":"read","repository":"a/b"}`, "GET /v1/app ", "GET /v1/repositories "}
	if fmt.Sprint(*asked) != fmt.Sprint(want) {
		t.Error(*asked)
	}
}

func TestErrors(t *testing.T) {
	for _, one := range []struct {
		status int
		text   string
		want   int
	}{
		{502, `{"error": "POST /x: 422 no", "status": 422}`, 422}, {403, `{"error": "not active", "status": 403}`, 403},
		{502, `{"error": "down", "status": 0}`, 0}, {502, `<html>`, 0}, {200, `[]`, 0}, {200, `{}`, 0}, {200, `{"token": 1}`, 0},
		{200, `{"token": ""}`, 0}, {302, ``, 0},
	} {
		b, _ := start(t, one.status, one.text)
		token, err := b.Token(context.Background(), "a/b", "read")
		if err == nil || github.StatusOf(err) != one.want || token != "" {
			t.Errorf("%d %s: %q %v", one.status, one.text, token, err)
		}
		if _, err := b.Installed(context.Background()); err == nil {
			t.Errorf("%d %s: no error", one.status, one.text)
		}
	}
	if _, err := New(filepath.Join(t.TempDir(), "missing")).Name(context.Background()); err == nil || github.StatusOf(err) != 0 {
		t.Error("without the broker:", err)
	}
}

func TestRepositoriesWithNumbers(t *testing.T) {
	b, _ := start(t, 200, `{"repositories": {"a/b": "main"}, "numbers": {"a/b": 7}, "failed": ["c"], "others": ["x"]}`)
	all, err := b.Repositories(context.Background())
	found := all.Found
	if err != nil || fmt.Sprint(all.Failed, all.Others) != "[c] [x]" || len(found) != 1 || found[0] != (platform.Installed{Number: 7, Name: "a/b", Branch: "main"}) {
		t.Error(found, err)
	}
	for _, answer := range []string{`{}`, `{"repositories": {"a/b": "main"}}`, `{"repositories": {"a/b": "main"}, "numbers": {"a/b": 0}}`} {
		b, _ := start(t, 200, answer)
		if found, err := b.Repositories(context.Background()); err == nil {
			t.Error(answer, found)
		}
	}
}
