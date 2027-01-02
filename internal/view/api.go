// Package view has what the coordinator tells the web page and the API. Both only show it. What a program gets to see is
// decided in the package desk.
package view

import "time"

// Missing is the answer if something does not exist, or the access token may not see it. It does not tell which.
const Missing = "This does not exist, or this access token may not see it."

// TokenState is what the access token of this request may do: none, read or write. Starting reviews also needs a budget.
type TokenState struct {
	Name   string    `json:"name"`
	API    string    `json:"api"`
	MCP    string    `json:"mcp"`
	Ends   time.Time `json:"ends"`
	Budget float64   `json:"budget_dollars_per_month"`
	Used   float64   `json:"used_dollars_this_month"`
}

// ActionState is running, done, refused or failed. "done" only says that the order was given. How a review goes on is in the
// review itself.
type ActionState struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Answer string `json:"answer"`
	Review *int64 `json:"review_id"` // the review it is about
}

// Limit for the cost.
type Limit struct {
	Name   string     `json:"name"`
	Limit  float64    `json:"limit_dollars"`
	Used   float64    `json:"used_dollars"`
	Resets *time.Time `json:"resets_at"`
	Hard   bool       `json:"hard"`
}

// Waiting is a review that runs or waits. PullRequest is null for a whole repository.
type Waiting struct {
	ID          int64     `json:"id"`
	Repository  string    `json:"repository"`
	PullRequest *int      `json:"pull_request"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	Reason      string    `json:"reason"`
	Next        time.Time `json:"next_step_at"`
	Deep        bool      `json:"deep"`
}

// Status of the service. The limits count for the whole server, also for repositories that this token may not see.
type Status struct {
	Version    string     `json:"version"`
	Alive      bool       `json:"service_alive"`
	LastActive *time.Time `json:"service_last_active"`
	Limits     []Limit    `json:"limits"`
	Queue      []Waiting  `json:"queue"`
	Token      TokenState `json:"access_token"`
}

// FullReview of a whole repository. offered: it is only estimated, and somebody has to start it. counting: the estimate is
// still to come.
type FullReview struct {
	ID       int64   `json:"id"`
	State    string  `json:"state"`
	Deep     bool    `json:"deep"`
	Estimate float64 `json:"estimated_dollars"`
}

// RepositoryState with what its reviews have cost. FullReview is the one that is counted, offered, waits or runs.
type RepositoryState struct {
	Name       string      `json:"name"`
	Active     bool        `json:"active"`
	Paused     *time.Time  `json:"paused_since"`
	Writes     bool        `json:"writes_on_github"`
	Reviews    int         `json:"reviews"`
	Cost       float64     `json:"dollars"`
	Recent     float64     `json:"dollars_last_30_days"`
	FullReview *FullReview `json:"full_review"`
}

// ReviewSummary of a job that has ended. Findings is null without a result, and if the number would tell about confidential
// findings.
type ReviewSummary struct {
	ID          int64     `json:"id"`
	Repository  string    `json:"repository"`
	PullRequest *int      `json:"pull_request"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	Reason      string    `json:"reason"`
	Verdict     *string   `json:"verdict"`
	Findings    *int      `json:"findings"`
	Lines       *int      `json:"lines"`
	Cost        float64   `json:"dollars"`
	At          time.Time `json:"at"`
}

// Reviews, the newest first. NextBefore is the value of "before" for the next page, null on the last one.
type Reviews struct {
	Reviews    []ReviewSummary `json:"reviews"`
	NextBefore *int64          `json:"next_before"`
}

// Finding of a review. Kind is defect or clean_code. Reason says why it is fixed or was left out, otherwise it is empty. Line
// is 0 if it concerns the file as a whole, which the change can have deleted.
type Finding struct {
	Kind         string `json:"kind"`
	Severity     string `json:"severity"`
	Title        string `json:"title"`
	Text         string `json:"text"`
	Path         string `json:"path"`
	Line         int    `json:"line"`
	Rule         string `json:"rule"`
	Confidential bool   `json:"confidential"`
	Reason       string `json:"reason"`
}

// Message of an analyser.
type Message struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Rule string `json:"rule"`
	Text string `json:"text"`
}

// Analyser with its messages, which are null if this token may not read confidential findings. Nobody has judged them, and a
// harmless rule can describe a security hole in plain words.
type Analyser struct {
	Name     string    `json:"name"`
	State    string    `json:"state"`
	Files    int       `json:"files"`
	Messages []Message `json:"messages"`
}

// Parts of a whole repository.
type Parts struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// ReviewDetails is one review. LeftOut were not reviewed, because they are too large. HiddenFindings: there are findings that
// could be security holes, and this token may not read them.
type ReviewDetails struct {
	ID             int64      `json:"id"`
	Repository     string     `json:"repository"`
	PullRequest    *int       `json:"pull_request"`
	Title          string     `json:"title"`
	Commit         string     `json:"commit"`
	State          string     `json:"state"`
	Reason         string     `json:"reason"`
	Deep           bool       `json:"deep"`
	Created        time.Time  `json:"created"`
	Cost           float64    `json:"dollars"`
	WebPage        *string    `json:"web_page"`
	Verdict        *string    `json:"verdict"`
	Model          *string    `json:"model"`
	Lines          *int       `json:"lines"`
	Finished       *time.Time `json:"finished"`
	Parts          *Parts     `json:"parts"`
	Findings       []Finding  `json:"findings"`
	Fixed          []Finding  `json:"fixed"`
	Dropped        []Finding  `json:"dropped"`
	Analysers      []Analyser `json:"analysers"`
	LeftOut        []string   `json:"files_left_out"`
	HiddenFindings bool       `json:"confidential_left_out"`
}

// DayCost of one day, in the time zone of the service.
type DayCost struct {
	Day  string  `json:"day"`
	Cost float64 `json:"dollars"`
}

// ModelCost of one model in one repository.
type ModelCost struct {
	Repository string  `json:"repository"`
	Model      string  `json:"model"`
	Calls      int     `json:"calls"`
	Input      int64   `json:"input_tokens"`
	Output     int64   `json:"output_tokens"`
	Cost       float64 `json:"dollars"`
}

// Consumption of some days.
type Consumption struct {
	Days   []DayCost   `json:"days"`
	Models []ModelCost `json:"models"`
	Cost   float64     `json:"dollars"`
}
