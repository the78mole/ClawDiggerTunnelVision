package broker

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"time"
)

const (
	// ClaudePath stands before the paths of the Claude API.
	ClaudePath = "/claude"
	// ClaudeURL is the address of the Claude API.
	ClaudeURL = "https://api.anthropic.com"
	// NotSent is a header of the answer if a request has not left this computer, so it cannot have cost anything.
	NotSent = "Clawdigger-Not-Sent"
	// The limit of the Messages API. https://platform.claude.com/docs/en/api/errors
	maxRequest = 32 << 20
)

// The only requests that reviews need.
var claudeRequests = []struct {
	method string
	path   *regexp.Regexp
}{
	{http.MethodPost, regexp.MustCompile(`^/v1/messages$`)},
	{http.MethodPost, regexp.MustCompile(`^/v1/messages/batches$`)},
	{http.MethodGet, regexp.MustCompile(`^/v1/messages/batches/[A-Za-z0-9_]{1,100}$`)},
	{http.MethodGet, regexp.MustCompile(`^/v1/messages/batches/[A-Za-z0-9_]{1,100}/results$`)},
	{http.MethodPost, regexp.MustCompile(`^/v1/messages/batches/[A-Za-z0-9_]{1,100}/cancel$`)},
}

// The only headers that go on. So none can name another key or workspace.
var claudeHeaders = []string{"Accept", "Anthropic-Version", "Content-Type", "Idempotency-Key"}

// Claude passes requests on to the address with the key. Nothing of them is kept or logged.
func Claude(address, key string) (http.Handler, error) {
	target, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true // the answer goes on as it is, and at once
	transport.ResponseHeaderTimeout = 15 * time.Minute
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1, // answers come in small pieces
		ErrorLog:      slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL = &url.URL{Scheme: target.Scheme, Host: target.Host, Path: r.In.URL.Path}
			r.Out.Host = ""
			r.Out.Header = http.Header{"User-Agent": {"clawdigger"}, "X-Api-Key": {key}}
			for _, name := range claudeHeaders {
				if value := r.In.Header.Get(name); value != "" {
					r.Out.Header.Set(name, value)
				}
			}
		},
	}
	proxy.ModifyResponse = func(answer *http.Response) error {
		answer.Header.Del(NotSent) // only the broker can say that
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		slog.Warn("Claude does not answer", "error", err)
		var failed *net.OpError
		if errors.As(err, &failed) && failed.Op == "dial" {
			w.Header().Set(NotSent, "true")
		}
		refuse(w, http.StatusBadGateway, "Claude does not answer")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(r) {
			slog.Warn("request to Claude refused", "method", r.Method)
			refuse(w, http.StatusForbidden, "this request to Claude is not possible")
			return
		}
		if r.ContentLength > maxRequest {
			refuse(w, http.StatusRequestEntityTooLarge, "the request is too large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequest)
		proxy.ServeHTTP(w, r)
	}), nil
}

func allowed(r *http.Request) bool {
	if r.URL.RawQuery != "" || r.Header.Get("Upgrade") != "" {
		return false
	}
	for _, one := range claudeRequests {
		if r.Method == one.method && one.path.MatchString(r.URL.Path) {
			return true
		}
	}
	return false
}
