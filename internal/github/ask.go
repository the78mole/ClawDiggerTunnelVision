package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func newClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		// A redirect would send the token to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ask sends a request with the token and reads the answer, which is nil if nobody needs it.
func ask(ctx context.Context, client *http.Client, method, address, token string, body, answer any) error {
	var content io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		content = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, address, content)
	if err != nil {
		return &Error{Text: "no usable address for a request to GitHub"}
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("User-Agent", "clawdigger")
	request.Header.Set("X-GitHub-Api-Version", version)
	where := method + " " + request.URL.EscapedPath()
	response, err := client.Do(request)
	if err != nil {
		if inner, ok := err.(*url.Error); ok { // without the address, which can contain names of branches
			err = inner.Err
		}
		return &Error{Text: where + ": no answer: " + err.Error()}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer+1))
	if err != nil || len(data) > maxAnswer {
		return &Error{Text: where + ": the answer is not readable or too long"}
	}
	if response.StatusCode/100 != 2 {
		return refused(where, response, data)
	}
	if answer == nil {
		return nil
	}
	if err := json.Unmarshal(data, answer); err != nil {
		return &Error{Text: where + ": the answer is no usable JSON"}
	}
	return nil
}

func refused(where string, response *http.Response, data []byte) error {
	var said struct{ Message string }
	_ = json.Unmarshal(data, &said)
	if len(said.Message) > 300 {
		said.Message = said.Message[:300]
	}
	status, hint := response.StatusCode, ""
	if status == http.StatusMovedPermanently || status == http.StatusTemporaryRedirect || status == http.StatusPermanentRedirect {
		hint = " (renamed or moved?)"
	}
	text := fmt.Sprintf("%s: %d %s%s", where, status, said.Message, hint)
	// GitHub also uses 403 when there were too many requests, which has nothing to do with rights.
	if status == http.StatusForbidden && (response.Header.Get("Retry-After") != "" ||
		response.Header.Get("X-RateLimit-Remaining") == "0" || strings.Contains(strings.ToLower(said.Message), "rate limit")) {
		status = http.StatusTooManyRequests
	}
	return &Error{status, text}
}
