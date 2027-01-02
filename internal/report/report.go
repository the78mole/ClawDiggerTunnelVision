// Package report has what the fixed checks of a review say: messages about lines, and what each tool did.
package report

import "strings"

// Syntax is the name of the rule for an error that makes a whole file unreadable.
const Syntax = "syntax"

// Deleted is the name of a report about files whose content the model does not get, and LeftOut is its state.
const (
	Deleted = "deleted files"
	LeftOut = "content not read, because the change is very large"
)

// Message of a tool about a line.
type Message struct {
	Tool string `json:"tool"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Rule string `json:"rule"`
	Text string `json:"text"`
}

// Report says what one tool did.
type Report struct {
	Tool     string    `json:"tool"`
	Files    int       `json:"files"`
	State    string    `json:"state"` // "ran", or why it did not
	Messages []Message `json:"messages"`
}

// Failed says whether the tool gave no result.
func (r Report) Failed() bool {
	return strings.HasPrefix(r.State, "failed") || strings.HasPrefix(r.State, "not installed")
}
