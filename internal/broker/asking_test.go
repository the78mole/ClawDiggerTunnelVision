package broker

import (
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/control"
)

func TestAskingRefusesWithoutAClearAnswer(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	asking := NewAsking(socket)
	if got := asking.Access("a/b"); got != control.None {
		t.Error("nobody answers, but there is access", got)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	status, body, asked := 200, "", ""
	go func() {
		_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { //nolint:gosec // only in this test
			asked = r.URL.Path
			w.WriteHeader(status)
			fmt.Fprint(w, body)
		}))
	}()
	for _, one := range []struct {
		status int
		body   string
		want   control.Access
	}{
		{200, `{"access":"full"}`, control.Full}, {200, `{"access":"ending"}`, control.Ending}, {200, `{"access":"none"}`, control.None},
		{200, `{"access":"all"}`, control.None}, {200, `{}`, control.None}, {200, "", control.None}, {500, `{"access":"full"}`, control.None},
	} {
		status, body = one.status, one.body
		if got := asking.Access("A/b"); got != one.want || asked != "/v1/access/a/b" {
			t.Error(one, got, asked)
		}
	}
	asked = ""
	status, body = 200, `{"access":"full"}`
	for _, name := range []string{"", "a", "a/b/c", "../x", "a/..", "a/b?x=1"} {
		if got := asking.Access(name); got != control.None || asked != "" {
			t.Errorf("%q: %v, asked %s", name, got, asked)
		}
	}
}
