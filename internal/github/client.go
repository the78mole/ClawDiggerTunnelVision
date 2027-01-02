package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/platform"
)

// What a token is for. The broker knows which rights belong to it, see internal/broker/broker.go.
const (
	Reading         = "read" // git and all requests that are not named below
	Commenting      = "comment"
	Closing         = "close" // conversations. Also to propose the settings file of a repository
	WritingIssues   = "issue"
	Reacting        = "react" // to a comment, if Commenting is not enough
	Checking        = "check" // the entry among the checks of a commit
	ReadingChecks   = "read-checks"
	ReadingStatuses = "read-statuses"
	Advising        = "advise" // drafts of security advisories
)

const (
	// REST does not know conversations.
	conversations = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { reviewThreads(first: 100, after: $after) {
    pageInfo { hasNextPage endCursor }
    nodes { id isResolved resolvedBy { login } comments(first: 1) { totalCount nodes { url } } } } } } }`
	resolve = `mutation($id: ID!) { resolveReviewThread(input: {threadId: $id}) { thread { isResolved } } }`
)

// Tokens come from the broker, the only one who knows the key of the GitHub App.
type Tokens interface {
	Token(ctx context.Context, repository, purpose string) (string, error)
	// Name of the account with which the app writes.
	Name(ctx context.Context) (string, error)
	// Installed are the repositories in which the app is installed, with their default branches.
	Installed(ctx context.Context) (map[string]string, error)
}

// Client talks to GitHub for the service. It writes comments and reviews, closes conversations, approves and proposes the
// settings file of a repository, nothing else.
type Client struct {
	url, api, graphql string
	appID             int64
	tokens            Tokens
	http              *http.Client

	mutex sync.Mutex
	name  string
}

// NewClient for the GitHub with this web page.
//
// @relation(REV-035, scope=function)
func NewClient(url string, appID int64, tokens Tokens) *Client {
	graphql := url + "/api/graphql"
	if url == publicURL {
		graphql = "https://api.github.com/graphql"
	}
	return &Client{url: url, api: API(url), graphql: graphql, appID: appID, tokens: tokens, http: newClient()}
}

// unusable is for answers in which something is missing that GitHub always sends.
func unusable(what string) error { return &Error{Text: "GitHub gave no usable answer about " + what} }

// StatusOf an error of GitHub, 0 for every other one.
func StatusOf(err error) int {
	if of := (*Error)(nil); errors.As(err, &of) {
		return of.Status
	}
	return 0
}

// IsLasting says whether GitHub refuses something in a way that another try soon does not change.
func IsLasting(err error) bool {
	status := StatusOf(err)
	return status >= 400 && status < 500 && status != http.StatusTooManyRequests
}

// quote a part of an address. Of other characters than letters, digits and "-._~", only those in safe stay.
func quote(text, safe string) string {
	var out strings.Builder
	for _, one := range []byte(text) {
		if one >= 'a' && one <= 'z' || one >= 'A' && one <= 'Z' || one >= '0' && one <= '9' || strings.IndexByte("-._~"+safe, one) >= 0 {
			out.WriteByte(one)
		} else {
			fmt.Fprintf(&out, "%%%02X", one)
		}
	}
	return out.String()
}

func (c *Client) call(ctx context.Context, method, path, token string, body, answer any) error {
	return ask(ctx, c.http, method, c.api+path, token, body, answer)
}

func (c *Client) get(ctx context.Context, name, path string, answer any) error {
	token, err := c.tokens.Token(ctx, name, Reading)
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodGet, "/repos/"+name+path, token, nil, answer)
}

// tokenFor names the missing permission in its error, which then has this status.
func (c *Client) tokenFor(ctx context.Context, name, purpose, permission string, status int) (string, error) {
	token, err := c.tokens.Token(ctx, name, purpose)
	if StatusOf(err) == http.StatusUnprocessableEntity {
		return "", &Error{status, fmt.Sprintf("the GitHub App has no permission \"%s: Read and write\" in %s (%s)", permission, name, err)}
	}
	return token, err
}

func (c *Client) write(ctx context.Context, name, method, path string, body any) error {
	token, err := c.tokenFor(ctx, name, Commenting, "Pull requests", 0)
	if err != nil {
		return err
	}
	return c.call(ctx, method, "/repos/"+name+path, token, body, nil)
}

// pageSize is the most that GitHub gives. A shorter page is the last one.
const pageSize = 100

// pages gives all entries of a list. items reads one page. With complete, too many pages are an error, for decisions that
// must not overlook an entry.
func pages[T any](ctx context.Context, c *Client, path, token string, complete bool, items func(json.RawMessage) ([]T, error)) ([]T, error) {
	found := []T{}
	for page := 1; page <= maxPages; page++ {
		var answer json.RawMessage
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("%sper_page=%d&page=%d", path, pageSize, page), token, nil, &answer); err != nil {
			return nil, err
		}
		more, err := items(answer)
		if err != nil {
			return nil, unusable("a list")
		}
		found = append(found, more...)
		if len(more) < pageSize {
			return found, nil
		}
	}
	if complete {
		return nil, &Error{http.StatusUnprocessableEntity, strings.TrimRight(path, "?") + " has too many entries"}
	}
	return found, nil
}

func plain[T any](answer json.RawMessage) (items []T, err error) {
	err = json.Unmarshal(answer, &items)
	if items == nil && err == nil {
		err = errors.New("no list")
	}
	return items, err
}

// list reads with the usual token.
func list[T any](ctx context.Context, c *Client, name, path string, complete bool) ([]T, error) {
	token, err := c.tokens.Token(ctx, name, Reading)
	if err != nil {
		return nil, err
	}
	return pages(ctx, c, "/repos/"+name+path, token, complete, plain[T])
}

// Each item with its own function, which can fail.
func each[T, R any](items []T, err error, change func(T) (R, error)) ([]R, error) {
	if err != nil {
		return nil, err
	}
	found := make([]R, 0, len(items))
	for _, item := range items {
		one, err := change(item)
		if err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, nil
}

// Access for git.
func (c *Client) Access(ctx context.Context, name string) (platform.Access, error) {
	token, err := c.tokens.Token(ctx, name, Reading)
	return platform.Access{Address: c.url + "/" + name + ".git", User: "x-access-token", Token: token}, err
}

// Installed are the repositories to which this service has access, with their default branches.
func (c *Client) Installed(ctx context.Context) (map[string]string, error) {
	return c.tokens.Installed(ctx)
}

// OwnName is the author of what this service writes.
func (c *Client) OwnName(ctx context.Context) (string, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.name != "" {
		return c.name, nil
	}
	name, err := c.tokens.Name(ctx)
	if err == nil {
		c.name = name
	}
	return name, err
}

type user struct {
	ID    int64
	Login string
}

// author of something. The account can be gone.
func author(of *user) user {
	if of == nil {
		return user{}
	}
	return *of
}

type side struct {
	SHA, Ref string
	Repo     *struct{ ID int64 }
}

type pull struct {
	Number     int
	Head, Base side
	Title      *string
	Body       *string
	Draft      bool
	State      string
	User       *user
	Mergeable  *bool
}

func text(of *string) string {
	if of == nil {
		return ""
	}
	return *of
}

func toPull(item pull) (platform.Pull, error) {
	if item.Number <= 0 || item.Head.SHA == "" || item.Base.SHA == "" || item.Base.Ref == "" || item.State == "" || item.Title == nil {
		return platform.Pull{}, unusable("a pull request")
	}
	by := author(item.User)
	found := platform.Pull{
		Number: item.Number, Head: item.Head.SHA, Base: item.Base.SHA, BaseBranch: item.Base.Ref, Title: *item.Title,
		Body: text(item.Body), Draft: item.Draft, Open: item.State == "open", Author: by.Login, AuthorID: by.ID,
		// There is no source if the fork was deleted.
		Fork: item.Head.Repo == nil || item.Base.Repo == nil || item.Head.Repo.ID != item.Base.Repo.ID,
	}
	if item.Base.Repo != nil {
		found.RepositoryNumber = item.Base.Repo.ID
	}
	// GitHub works this out in the background, and only after somebody has asked for this one pull request.
	if item.Mergeable != nil {
		conflict := !*item.Mergeable
		found.Conflict = &conflict
	}
	return found, nil
}

// Number of a repository, which never changes, unlike its name.
func (c *Client) Number(ctx context.Context, name string) (int64, error) {
	var item struct{ ID int64 }
	if err := c.get(ctx, name, "", &item); err != nil {
		return 0, err
	}
	if item.ID <= 0 {
		return 0, unusable("the repository")
	}
	return item.ID, nil
}

// OpenPulls are all open pull requests, the newest first.
func (c *Client) OpenPulls(ctx context.Context, name string) ([]platform.Pull, error) {
	items, err := list[pull](ctx, c, name, "/pulls?state=open&sort=created&direction=desc&", false)
	return each(items, err, toPull)
}

// Pull request with this number.
func (c *Client) Pull(ctx context.Context, name string, number int) (platform.Pull, error) {
	var item pull
	if err := c.get(ctx, name, fmt.Sprintf("/pulls/%d", number), &item); err != nil {
		return platform.Pull{}, err
	}
	return toPull(item)
}

// File gives the text of a file on the default branch, and whether there is one.
func (c *Client) File(ctx context.Context, name, path string) (content string, exists bool, err error) {
	var answer json.RawMessage
	if err := c.get(ctx, name, "/contents/"+quote(path, "/"), &answer); StatusOf(err) == http.StatusNotFound {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	var item struct{ Type, Content string }
	if json.Unmarshal(answer, &item) != nil || item.Type != "file" { // a folder is a list
		return "", false, nil
	}
	data, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(item.Content))
	if err != nil {
		return "", false, unusable("a file")
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), true, nil
}

func (c *Client) commit(ctx context.Context, name, path string, read func(json.RawMessage) string) (string, error) {
	var answer json.RawMessage
	if err := c.get(ctx, name, path, &answer); err != nil {
		return "", err
	}
	if sha := read(answer); sha != "" {
		return sha, nil
	}
	return "", unusable("a commit")
}

func shaOf(answer json.RawMessage) string {
	var item struct{ SHA string }
	_ = json.Unmarshal(answer, &item)
	return item.SHA
}

func objectOf(answer json.RawMessage) string {
	var item struct{ Object struct{ SHA string } }
	_ = json.Unmarshal(answer, &item)
	return item.Object.SHA
}

// NewestCommit of a branch.
func (c *Client) NewestCommit(ctx context.Context, name, branch string) (string, error) {
	return c.commit(ctx, name, "/git/ref/heads/"+quote(branch, "/"), objectOf)
}

// DefaultCommit is the newest one of the default branch.
func (c *Client) DefaultCommit(ctx context.Context, name string) (string, error) {
	return c.commit(ctx, name, "/commits/HEAD", shaOf)
}

// MergeBase is the commit from which on the change of a pull request into branch counts.
func (c *Client) MergeBase(ctx context.Context, name, branch, head string) (string, error) {
	return c.commit(ctx, name, "/compare/"+quote(branch, "/")+"..."+head+"?per_page=1", func(answer json.RawMessage) string {
		var item struct {
			Base struct{ SHA string } `json:"merge_base_commit"`
		}
		_ = json.Unmarshal(answer, &item)
		return item.Base.SHA
	})
}

// Group of a person by the role in the repository. Without a clear answer: Outside.
//
// The account has to be the one that was seen, because somebody else can take over a name.
//
// @relation(REV-113, scope=function)
func (c *Client) Group(ctx context.Context, name, login string, account int64) (string, error) {
	if login == "" || account == 0 { // the account is gone
		return platform.Outside, nil
	}
	var answer struct {
		User       *user
		Role       string `json:"role_name"`
		Permission string
	}
	if err := c.get(ctx, name, "/collaborators/"+quote(login, "")+"/permission", &answer); StatusOf(err) == http.StatusNotFound {
		return platform.Outside, nil
	} else if err != nil {
		return "", err
	}
	if answer.User == nil || answer.User.ID != account {
		return platform.Outside, nil
	}
	// Own roles of an organisation only show up in "permission" as what they are based on.
	switch {
	case answer.Role == "admin" || answer.Role == "maintain" || answer.Permission == "admin":
		return platform.Maintainers, nil
	case answer.Role == "write" || answer.Role == "triage" || answer.Permission == "write":
		return platform.Collaborators, nil
	}
	return platform.Outside, nil
}

type post struct {
	ID       int64
	User     *user
	Body     *string
	State    string
	CommitID *string `json:"commit_id"`
	Path     *string
	Line     *int   `json:"original_line"`
	HTMLURL  string `json:"html_url"`
	Created  string `json:"created_at"`
	Updated  string `json:"updated_at"`
}

func toPost(item post) (platform.Post, error) {
	if item.ID <= 0 {
		return platform.Post{}, unusable("a comment")
	}
	return platform.Post{ID: item.ID, Author: author(item.User).Login, Text: text(item.Body)}, nil
}

// Comments in the conversation of a pull request.
func (c *Client) Comments(ctx context.Context, name string, number int) ([]platform.Post, error) {
	items, err := list[post](ctx, c, name, fmt.Sprintf("/issues/%d/comments?", number), false)
	return each(items, err, toPost)
}

var pullOf = regexp.MustCompile(`/pull/([0-9]+)#`)

// Spoken are comments that were written or changed since then, the oldest first. Those of issues are among them, or a
// long list of them would hide where to go on.
func (c *Client) Spoken(ctx context.Context, name, since string) ([]platform.Spoken, error) {
	items, err := list[post](ctx, c, name, "/issues/comments?sort=updated&direction=asc&since="+quote(since, "/")+"&", false)
	return each(items, err, func(item post) (platform.Spoken, error) {
		one, err := toPost(item)
		if err != nil || item.Created == "" || item.Updated == "" {
			return platform.Spoken{}, unusable("a comment")
		}
		found := platform.Spoken{Post: one, AuthorID: author(item.User).ID, Created: item.Created, Updated: item.Updated}
		if match := pullOf.FindStringSubmatch(item.HTMLURL); match != nil {
			found.Number, err = strconv.Atoi(match[1])
		}
		return found, err
	})
}

// Reviews of a pull request, by everybody.
func (c *Client) Reviews(ctx context.Context, name string, number int) ([]platform.Post, error) {
	items, err := list[post](ctx, c, name, fmt.Sprintf("/pulls/%d/reviews?", number), false)
	return each(items, err, toPost)
}

// Remarks are the comments on lines and files.
func (c *Client) Remarks(ctx context.Context, name string, number int) ([]platform.Placed, error) {
	items, err := list[post](ctx, c, name, fmt.Sprintf("/pulls/%d/comments?", number), false)
	return each(items, err, func(item post) (platform.Placed, error) {
		one, err := toPost(item)
		if err != nil || item.Path == nil {
			return platform.Placed{}, unusable("a comment")
		}
		found := platform.Placed{Post: one, Path: *item.Path}
		if item.Line != nil {
			found.Line = *item.Line
		}
		return found, nil
	})
}

type graphError struct{ Type, Message string }

// graphErrors come with the status 200.
type graphErrors []graphError

// String is the first one, to go on with another text.
func (e graphErrors) String() string {
	if len(e) == 0 {
		return ""
	}
	return fmt.Sprintf(": %.300s", e[0].Type+" "+e[0].Message)
}

// Conversations on lines, by the ID of their first comment.
func (c *Client) Conversations(ctx context.Context, name string, number int) (map[int64]platform.Conversation, error) {
	owner, short, _ := strings.Cut(name, "/")
	found := map[int64]platform.Conversation{}
	var after *string
	for range maxPages {
		token, err := c.tokens.Token(ctx, name, Reading)
		if err != nil {
			return nil, err
		}
		var answer struct {
			Errors graphErrors
			Data   struct {
				Repository struct {
					PullRequest struct {
						ReviewThreads *struct {
							PageInfo *struct {
								HasNextPage bool
								EndCursor   *string
							}
							Nodes []struct {
								ID         string
								IsResolved bool
								ResolvedBy *user
								Comments   struct {
									TotalCount int
									Nodes      []struct{ URL string }
								}
							}
						}
					}
				}
			}
		}
		if err := ask(ctx, c.http, http.MethodPost, c.graphql, token, map[string]any{"query": conversations,
			"variables": map[string]any{"owner": owner, "name": short, "number": number, "after": after}}, &answer); err != nil {
			return nil, err
		}
		threads := answer.Data.Repository.PullRequest.ReviewThreads
		if threads == nil || threads.PageInfo == nil {
			return nil, &Error{Text: unusable("conversations").Error() + answer.Errors.String()}
		}
		for _, thread := range threads.Nodes {
			if len(thread.Comments.Nodes) == 0 {
				continue
			}
			_, number, _ := strings.Cut(thread.Comments.Nodes[0].URL, "discussion_r")
			first, err := strconv.ParseInt(number, 10, 64)
			if err != nil || thread.ID == "" {
				return nil, unusable("conversations")
			}
			found[first] = platform.Conversation{ID: thread.ID, Closed: thread.IsResolved, By: author(thread.ResolvedBy).Login,
				Answered: thread.Comments.TotalCount > 1}
		}
		if !threads.PageInfo.HasNextPage {
			break
		}
		after = threads.PageInfo.EndCursor
	}
	return found, nil
}

// CloseConversation marks it as resolved. It needs more rights than everything else.
//
// @relation(REV-041, REV-118, scope=function)
func (c *Client) CloseConversation(ctx context.Context, name, conversation string) error {
	token, err := c.tokenFor(ctx, name, Closing, "Contents", http.StatusForbidden)
	if err != nil {
		return err
	}
	var answer struct{ Errors graphErrors }
	if err := ask(ctx, c.http, http.MethodPost, c.graphql, token, map[string]any{"query": resolve,
		"variables": map[string]any{"id": conversation}}, &answer); err != nil {
		return err
	}
	if len(answer.Errors) == 0 { // GraphQL also answers errors with the status 200
		return nil
	}
	status := http.StatusForbidden
	if slices.ContainsFunc(answer.Errors, func(one graphError) bool { return one.Type == "RATE_LIMITED" }) {
		status = http.StatusTooManyRequests
	}
	return &Error{status, "the conversation stays open" + answer.Errors.String()}
}

var hunk = regexp.MustCompile(`^@@ -[0-9]+(?:,[0-9]+)? \+([0-9]+)(?:,[0-9]+)? @@`)

// VisibleLines of the new files that the platform shows in the change. Only they can get a remark.
func (c *Client) VisibleLines(ctx context.Context, name, base, head string) (map[string][]int, error) {
	var answer struct {
		Files []struct{ Filename, Patch string }
	}
	if err := c.get(ctx, name, "/compare/"+base+"..."+head+"?per_page=1", &answer); err != nil {
		return nil, err
	}
	found := map[string][]int{}
	for _, file := range answer.Files {
		lines, number := []int{}, 0
		for line := range strings.SplitSeq(file.Patch, "\n") {
			if match := hunk.FindStringSubmatch(line); match != nil {
				number, _ = strconv.Atoi(match[1])
			} else if strings.HasPrefix(line, "+") || strings.HasPrefix(line, " ") {
				lines = append(lines, number)
				number++
			}
		}
		found[file.Filename] = lines
	}
	return found, nil
}

type object = map[string]any

// WriteComment adds one to the conversation of a pull request, or replaces an earlier one if replaces is not 0.
func (c *Client) WriteComment(ctx context.Context, name string, number int, text string, replaces int64) error {
	if replaces != 0 {
		return c.write(ctx, name, http.MethodPatch, fmt.Sprintf("/issues/comments/%d", replaces), object{"body": text})
	}
	return c.write(ctx, name, http.MethodPost, fmt.Sprintf("/issues/%d/comments", number), object{"body": text})
}

// RewriteRemark replaces the text of a comment on a line that this service has written.
func (c *Client) RewriteRemark(ctx context.Context, name string, remark int64, text string) error {
	return c.write(ctx, name, http.MethodPatch, fmt.Sprintf("/pulls/comments/%d", remark), object{"body": text})
}

// RewriteReview replaces the text of a review that this service has written. Its comments on lines stay.
func (c *Client) RewriteReview(ctx context.Context, name string, number int, review int64, text string) error {
	return c.write(ctx, name, http.MethodPut, fmt.Sprintf("/pulls/%d/reviews/%d", number, review), object{"body": text})
}

// WriteFileRemark is a comment on a file that the pull request changes. It has a conversation like one on a line. Together
// with the review, GitHub only takes comments on lines.
func (c *Client) WriteFileRemark(ctx context.Context, name string, number int, commit string, remark platform.Remark) error {
	return c.write(ctx, name, http.MethodPost, fmt.Sprintf("/pulls/%d/comments", number),
		object{"body": remark.Text, "path": remark.Path, "commit_id": commit, "subject_type": "file"})
}

// WriteReview neither approves nor blocks. commit is empty if it is no longer in the pull request.
//
// @relation(REV-012, scope=function)
func (c *Client) WriteReview(ctx context.Context, name string, number int, commit, text string, remarks []platform.Remark) error {
	comments := []object{}
	for _, remark := range remarks {
		comments = append(comments, object{"path": remark.Path, "line": remark.Line, "side": "RIGHT", "body": remark.Text})
	}
	body := object{"event": "COMMENT", "body": text, "comments": comments}
	if commit != "" {
		body["commit_id"] = commit
	}
	return c.write(ctx, name, http.MethodPost, fmt.Sprintf("/pulls/%d/reviews", number), body)
}

// Approvals that stand and all reviews that were dismissed, of everybody.
func (c *Client) Approvals(ctx context.Context, name string, number int) ([]platform.Approval, error) {
	items, err := list[post](ctx, c, name, fmt.Sprintf("/pulls/%d/reviews?", number), true)
	// GitHub does not tell what a dismissed review was before.
	items = slices.DeleteFunc(items, func(item post) bool { return item.State != "APPROVED" && item.State != "DISMISSED" })
	return each(items, err, func(item post) (platform.Approval, error) {
		one, err := toPost(item)
		return platform.Approval{Post: one, Commit: text(item.CommitID), Stands: item.State == "APPROVED"}, err
	})
}

// Approve this commit, and not what was pushed after it.
//
// @relation(REV-012, scope=function)
func (c *Client) Approve(ctx context.Context, name string, number int, commit, text string) error {
	if commit == "" {
		return &Error{Text: "an approval needs a commit"}
	}
	return c.write(ctx, name, http.MethodPost, fmt.Sprintf("/pulls/%d/reviews", number),
		object{"event": "APPROVE", "body": text, "commit_id": commit})
}

// Dismiss an approval.
func (c *Client) Dismiss(ctx context.Context, name string, number int, review int64, reason string) error {
	return c.write(ctx, name, http.MethodPut, fmt.Sprintf("/pulls/%d/reviews/%d/dismissals", number, review), object{"message": reason})
}

// ChangedFiles of a pull request, also the earlier names of moved files. Too many to see all are an error.
func (c *Client) ChangedFiles(ctx context.Context, name string, number int) ([]string, error) {
	type file struct {
		Filename string
		Previous string `json:"previous_filename"`
	}
	items, err := list[file](ctx, c, name, fmt.Sprintf("/pulls/%d/files?", number), true)
	if err != nil {
		return nil, err
	}
	found := []string{}
	for _, item := range items {
		if item.Filename == "" {
			return nil, unusable("the changed files")
		}
		found = append(found, item.Filename)
		if item.Previous != "" {
			found = append(found, item.Previous)
		}
	}
	return found, nil
}

type run struct {
	ID   int64
	Name string
	App  *struct {
		ID   int64
		Slug string
	}
	Status     string
	Conclusion *string
	Count      *int `json:"latest_check_runs_count"`
}

// state of a check or of a workflow. What ends in another way has failed, was cancelled or needs a person.
func (r run) state() string {
	if r.Status != "completed" {
		return "running"
	}
	switch text(r.Conclusion) {
	case "success":
		return "passed"
	case "neutral", "skipped":
		return "skipped"
	}
	return "failed"
}

// CI gives the checks of a commit without those of this service: "passed", "running", "failed" or "skipped".
//
// @relation(REV-011, scope=function)
func (c *Client) CI(ctx context.Context, name, commit string) (map[string]string, error) {
	token, err := c.tokenFor(ctx, name, ReadingChecks, "Checks", http.StatusForbidden)
	if err != nil {
		return nil, err
	}
	path := "/repos/" + name + "/commits/" + commit
	inside := func(key string) func(json.RawMessage) ([]run, error) {
		return func(answer json.RawMessage) ([]run, error) {
			var all map[string]json.RawMessage
			if err := json.Unmarshal(answer, &all); err != nil {
				return nil, err
			}
			return plain[run](all[key])
		}
	}
	found := map[string]string{}
	suites, err := pages(ctx, c, path+"/check-suites?", token, true, inside("check_suites"))
	if err != nil {
		return nil, err
	}
	for _, suite := range suites {
		if suite.Count == nil || suite.Status == "" {
			return nil, unusable("the checks")
		}
		var id int64
		slug := ""
		if suite.App != nil {
			id, slug = suite.App.ID, suite.App.Slug
		}
		// GitHub adds an empty one for every app that may write checks. It waits for ever.
		if id == c.appID || *suite.Count == 0 && slug != "github-actions" {
			continue
		}
		// Jobs that need others only appear once those are finished. The suite knows of them.
		if suite.Status != "completed" || *suite.Count == 0 {
			if slug == "" {
				slug = "None"
			}
			found[fmt.Sprintf("suite %d of %s", suite.ID, slug)] = suite.state()
		}
	}
	runs, err := pages(ctx, c, path+"/check-runs?", token, true, inside("check_runs"))
	if err != nil {
		return nil, err
	}
	for _, one := range runs {
		if one.Name == "" || one.Status == "" {
			return nil, unusable("the checks")
		}
		if one.App == nil || one.App.ID != c.appID {
			found[fmt.Sprintf("%s (%d)", one.Name, one.ID)] = one.state()
		}
	}
	// Without the right, the usual token has to do. If it does not, the error of GitHub tells so.
	token, err = c.tokens.Token(ctx, name, ReadingStatuses)
	if StatusOf(err) == http.StatusUnprocessableEntity {
		token, err = c.tokens.Token(ctx, name, Reading)
	}
	if err != nil {
		return nil, err
	}
	type status struct{ Context, State string }
	statuses, err := pages(ctx, c, path+"/status?", token, true, func(answer json.RawMessage) ([]status, error) {
		var all struct{ Statuses json.RawMessage }
		if err := json.Unmarshal(answer, &all); err != nil {
			return nil, err
		}
		return plain[status](all.Statuses)
	})
	if err != nil {
		return nil, err
	}
	for _, one := range statuses {
		state := "failed"
		switch one.State {
		case "success":
			state = "passed"
		case "pending":
			state = "running"
		}
		found["status "+one.Context] = state
	}
	return found, nil
}

// MarkSeen puts a sign on a comment of a person that it was read. A second time changes nothing.
//
// @relation(REV-043, scope=function)
func (c *Client) MarkSeen(ctx context.Context, name string, comment int64) error {
	path, body := fmt.Sprintf("/issues/comments/%d/reactions", comment), object{"content": "eyes"}
	err := c.write(ctx, name, http.MethodPost, path, body)
	if StatusOf(err) != http.StatusForbidden {
		return err
	}
	token, err := c.tokenFor(ctx, name, Reacting, "Issues", http.StatusForbidden)
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodPost, "/repos/"+name+path, token, body, nil)
}

// present is the address of something. GitHub always gives it.
func present(address string) (string, error) {
	if address == "" {
		return "", unusable("an address")
	}
	return address, nil
}

// numbered is an answer with the ID or number of what was written.
type numbered struct {
	ID      int64
	Number  int
	HTMLURL string `json:"html_url"`
}

// ShowCheck adds a check to a commit, or changes run if it is not 0, and gives its ID. address is the page with more.
//
// @relation(REV-044, scope=function)
func (c *Client) ShowCheck(ctx context.Context, name, head string, job, run int64, address string, check platform.Check) (int64, error) {
	token, err := c.tokenFor(ctx, name, Checking, "Checks", http.StatusForbidden)
	if err != nil {
		return 0, err
	}
	body := object{"name": "ClawDigger", "external_id": strconv.FormatInt(job, 10), "details_url": address,
		"output": object{"title": check.Title, "summary": check.Summary}}
	if check.Conclusion != "" { // GitHub sets the status "completed" itself
		body["conclusion"] = check.Conclusion
	} else {
		body["status"] = check.Status
	}
	path := "/repos/" + name + "/check-runs"
	if run != 0 {
		return run, c.call(ctx, http.MethodPatch, fmt.Sprintf("%s/%d", path, run), token, body, nil)
	}
	body["head_sha"] = head
	var answer numbered
	if err := c.call(ctx, http.MethodPost, path, token, body, &answer); err != nil {
		return 0, err
	}
	if answer.ID <= 0 {
		return 0, unusable("the new check")
	}
	return answer.ID, nil
}

// WriteIssue gives its number. It replaces issue number, or if this is 0 a recent one that starts with mark.
//
// @relation(REV-053, scope=function)
func (c *Client) WriteIssue(ctx context.Context, name, title, text, mark string, number int) (int, error) {
	token, err := c.tokenFor(ctx, name, WritingIssues, "Issues", http.StatusForbidden)
	if err != nil {
		return 0, err
	}
	path := "/repos/" + name + "/issues"
	if number == 0 {
		var recent []struct {
			Number int
			User   *user
			Body   *string
		}
		if err := c.call(ctx, http.MethodGet, path+"?state=all&sort=created&direction=desc&per_page=100", token, nil, &recent); err != nil {
			return 0, err
		}
		own, err := c.OwnName(ctx)
		if err != nil {
			return 0, err
		}
		for _, one := range recent {
			if author(one.User).Login == own && one.Body != nil && strings.HasPrefix(*one.Body, mark) {
				number = one.Number
				break
			}
		}
	}
	body := object{"title": title, "body": text}
	if number != 0 {
		return number, c.call(ctx, http.MethodPatch, fmt.Sprintf("%s/%d", path, number), token, body, nil)
	}
	var answer numbered
	if err := c.call(ctx, http.MethodPost, path, token, body, &answer); err != nil {
		return 0, err
	}
	if answer.Number <= 0 {
		return 0, unusable("the new issue")
	}
	return answer.Number, nil
}

// WriteAdvisory is a private draft about security holes. It gives its address, also if one that starts with mark exists.
//
// @relation(REV-053, REV-121, scope=function)
func (c *Client) WriteAdvisory(ctx context.Context, name, title, text, mark, severity string) (string, error) {
	token, err := c.tokens.Token(ctx, name, Advising)
	if err != nil {
		return "", err
	}
	path := "/repos/" + name + "/security-advisories"
	var drafts []struct {
		Description *string
		HTMLURL     string `json:"html_url"`
	}
	if err := c.call(ctx, http.MethodGet, path+"?state=draft&sort=created&direction=desc&per_page=100", token, nil, &drafts); err != nil {
		return "", err
	}
	for _, draft := range drafts {
		if draft.Description != nil && strings.HasPrefix(*draft.Description, mark) {
			return present(draft.HTMLURL)
		}
	}
	_, short, _ := strings.Cut(name, "/")
	var answer numbered
	if err := c.call(ctx, http.MethodPost, path, token, object{"summary": title, "description": text, "severity": severity,
		"vulnerabilities": []object{{"package": object{"ecosystem": "other", "name": short}}}}, &answer); err != nil {
		return "", err
	}
	return present(answer.HTMLURL)
}

// ProposeFile opens a pull request that adds a file, and gives its address. If there ever was one from branch, also a
// closed one, it gives that instead. It goes on where an interrupted attempt has stopped.
//
// @relation(REV-087, scope=function)
func (c *Client) ProposeFile(ctx context.Context, name, path, text, branch, title, body string) (string, error) {
	token, err := c.tokenFor(ctx, name, Closing, `Contents" and "Pull requests`, http.StatusForbidden)
	if err != nil {
		return "", err
	}
	where := "/repos/" + name
	owner, _, _ := strings.Cut(name, "/")
	var before []numbered
	if err := c.call(ctx, http.MethodGet, where+"/pulls?head="+quote(owner, "/")+":"+quote(branch, "")+"&state=all", token, nil, &before); err != nil {
		return "", err
	}
	if len(before) > 0 {
		return present(before[0].HTMLURL)
	}
	var repository struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.call(ctx, http.MethodGet, where, token, nil, &repository); err != nil {
		return "", err
	}
	target := repository.DefaultBranch
	if target == "" {
		return "", unusable("the default branch")
	}
	err = c.call(ctx, http.MethodGet, where+"/git/ref/heads/"+quote(branch, "/"), token, nil, nil)
	if StatusOf(err) == http.StatusNotFound {
		var ref json.RawMessage
		if err := c.call(ctx, http.MethodGet, where+"/git/ref/heads/"+quote(target, "/"), token, nil, &ref); err != nil {
			return "", err
		}
		commit := objectOf(ref)
		if commit == "" {
			return "", unusable("the default branch")
		}
		err = c.call(ctx, http.MethodPost, where+"/git/refs", token, object{"ref": "refs/heads/" + branch, "sha": commit}, nil)
	}
	if err != nil {
		return "", err
	}
	err = c.call(ctx, http.MethodGet, where+"/contents/"+quote(path, "/")+"?ref="+quote(branch, ""), token, nil, nil)
	if StatusOf(err) == http.StatusNotFound {
		err = c.call(ctx, http.MethodPut, where+"/contents/"+quote(path, "/"), token, object{"message": title,
			"content": base64.StdEncoding.EncodeToString([]byte(text)), "branch": branch}, nil)
	}
	if err != nil {
		return "", err
	}
	var answer numbered
	if err := c.call(ctx, http.MethodPost, where+"/pulls", token,
		object{"title": title, "head": branch, "base": target, "body": body}, &answer); err != nil {
		return "", err
	}
	return present(answer.HTMLURL)
}
