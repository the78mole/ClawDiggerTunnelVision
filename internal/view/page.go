package view

import (
	"encoding/json"
	"time"
)

// Menu stands on every page.
type Menu struct {
	Needs  int `json:"needs"`  // things that need a person
	Active int `json:"active"` // repositories
}

// Kinds of what needs a person.
const (
	Blocking     = "blocking"
	Failed       = "failed"
	Unwritten    = "unwritten"
	Permission   = "permission"
	NotInstalled = "not installed"
	TwoFiles     = "two files"
	Unknown      = "unknown"
	UnknownOwn   = "unknown own"
)

// NeedDays is after how many days a pull request or a failed review is not named any more. Nothing stored says whether somebody
// has merged or closed the pull request since its last review.
const NeedDays = 14

// CostDays are shown with their cost.
const CostDays = 30

// Entry of a settings file that this version does not know.
type Entry struct {
	Line int    `json:"line"`
	Name string `json:"name"`
}

// Need of a person. The kind says which of the fields have a value. Only UnknownOwn belongs to no repository. Permission only has
// a job if confidential findings of a whole repository could not go into a private draft.
type Need struct {
	Kind       string         `json:"kind"`
	Repository string         `json:"repository"`
	Number     int            `json:"number"` // of the pull request, 0: none, or the whole repository
	Job        int64          `json:"job"`
	Title      string         `json:"title"`
	Reason     string         `json:"reason"`
	Levels     map[string]int `json:"levels"`  // findings of the review by severity
	Pending    *int           `json:"pending"` // how many of them are open on the platform, null: it has no list of them
	File       string         `json:"file"`    // the settings file that counts
	Overruled  string         `json:"overruled"`
	Unknown    []Entry        `json:"unknown"`
	CanOrder   bool           `json:"can_order"` // a comment with a command would start it again
}

// What a job waits for.
const (
	ForBatch    = "batch"
	ForConflict = "conflict"
	ForLimit    = "limit"
	ForAttempt  = "attempt"
	ForReason   = "reason"
	ForTurn     = "turn"
	ForStart    = "start"
	ForPushes   = "pushes"
)

// Steps of a review that runs.
type Steps struct {
	Names   []string `json:"steps"`
	Done    int      `json:"done"`
	Found   int      `json:"found"`
	Dropped int      `json:"dropped"`
	Decided bool     `json:"decided"`
}

// Whole repository under review.
type Whole struct {
	IsCounting bool       `json:"is_counting"` // the files, before there is an estimate
	Batch      bool       `json:"batch"`
	FinishBy   *time.Time `json:"finish_by"`
	Ended      string     `json:"ended"`
	Done       int        `json:"done"` // parts, also of the reviews that this one goes on with
	Total      int        `json:"total"`
	Before     int        `json:"before"` // parts that were finished before
	Lines      int        `json:"lines"`
	Estimate   float64    `json:"estimate"` // of all own parts
	Half       float64    `json:"half"`     // with batches
	IsOpen     bool       `json:"is_open"`  // some parts are not finished
}

// Job that runs, waits or has ended.
type Job struct {
	ID         int64      `json:"id"`
	Repository string     `json:"repository"`
	Number     int        `json:"number"` // 0: the whole repository
	Title      string     `json:"title"`
	Head       string     `json:"head"`
	State      string     `json:"state"`
	Reason     string     `json:"reason"`
	WaitsFor   string     `json:"waits_for"`
	Ready      time.Time  `json:"ready"`
	Created    time.Time  `json:"created"`
	Batched    *time.Time `json:"batched"`
	Deep       bool       `json:"deep"`
	HasBegun   bool       `json:"has_begun"`
	CanStart   bool       `json:"can_start"` // a person can start it at once
	Cost       float64    `json:"cost"`
	Steps      *Steps     `json:"steps"`
	Whole      *Whole     `json:"whole"`
}

// Line of the list of reviews.
type Line struct {
	ID         int64          `json:"id"`
	Repository string         `json:"repository"`
	Number     int            `json:"number"`
	Title      string         `json:"title"`
	State      string         `json:"state"`
	Reason     string         `json:"reason"`
	Verdict    string         `json:"verdict"`
	Levels     map[string]int `json:"levels"`
	Lines      int            `json:"lines"`
	Cost       float64        `json:"cost"`
	At         time.Time      `json:"at"`
}

// Lines are one page of the list. Older is the value of "before" for the next one, 0: it was the last.
type Lines struct {
	Lines []Line `json:"lines"`
	Older int64  `json:"older"`
}

// Overview is the first page. With "before", it only has the reviews.
type Overview struct {
	Menu       Menu       `json:"menu"`
	LastActive *time.Time `json:"last_active"`
	IsAlive    bool       `json:"is_alive"`
	Paused     []string   `json:"paused"`
	Needs      []Need     `json:"needs"`
	Running    []Job      `json:"running"`
	Waiting    []Job      `json:"waiting"`
	Limits     []Limit    `json:"limits"`
	Reviews    Lines      `json:"reviews"`
}

// Repository in the list.
type Repository struct {
	Name       string     `json:"name"`
	IsActive   bool       `json:"is_active"`
	IsFixed    bool       `json:"is_fixed"`   // by the settings of the service
	IsMissing  bool       `json:"is_missing"` // the GitHub App is not installed there
	IsUnknown  bool       `json:"is_unknown"` // the service has never reached it, so there is nothing to pause or to review
	Publishes  bool       `json:"publishes"`
	Paused     *time.Time `json:"paused"`
	HasUnknown bool       `json:"has_unknown"`
	Reviews    int        `json:"reviews"`
	Pulls      int        `json:"pulls"`
	Recent     float64    `json:"recent"`
	Cost       float64    `json:"cost"`
}

// Repositories with the state of the list of the GitHub App.
type Repositories struct {
	Menu     Menu         `json:"menu"`
	Searched *time.Time   `json:"searched"`
	Error    string       `json:"error"`
	Others   []string     `json:"others"` // accounts that are left out, because the settings do not name them
	Active   []Repository `json:"active"`
	Offered  []Repository `json:"offered"`
}

// Setup is what is known of the settings file of a repository.
type Setup struct {
	Exists    bool    `json:"exists"`
	File      string  `json:"file"`
	Overruled string  `json:"overruled"`
	Unknown   []Entry `json:"unknown"`
	Pull      string  `json:"pull"`
	Refused   string  `json:"refused"`
}

// Command with what it has cost.
type Command struct {
	Command string      `json:"command"`
	Author  string      `json:"author"`
	Times   int         `json:"times"`
	Models  []ModelCost `json:"models"`
	Cost    float64     `json:"cost"`
}

// Rest of a whole repository that somebody can order.
type Rest struct {
	Done  int    `json:"done"`
	Total int    `json:"total"`
	Head  string `json:"head"`
}

// RepositoryPage has everything about one.
type RepositoryPage struct {
	Menu       Menu       `json:"menu"`
	Repository Repository `json:"repository"`
	Branch     string     `json:"branch"`
	Setup      *Setup     `json:"setup"` // null: nobody has looked yet
	Commands   []Command  `json:"commands"`
	Open       *Job       `json:"open"` // review of the whole repository
	Rest       *Rest      `json:"rest"`
	Last       *Job       `json:"last"`
	Limits     []Limit    `json:"limits"`
	Reviews    Lines      `json:"reviews"`
}

// OnPlatform is where the result of a whole repository stands.
type OnPlatform struct {
	State   string   `json:"state"`
	Reason  string   `json:"reason"`
	Issue   int      `json:"issue"`
	Drafts  []string `json:"drafts"`
	Refused string   `json:"refused"`
}

// JobPage is one review. Data is what the engine wrote.
type JobPage struct {
	Menu       Menu            `json:"menu"`
	Job        Job             `json:"job"`
	HasReview  bool            `json:"has_review"`
	Lines      int             `json:"lines"`
	Model      string          `json:"model"`
	At         time.Time       `json:"at"`
	Data       json.RawMessage `json:"data"`
	Guide      json.RawMessage `json:"guide"`
	OnPlatform *OnPlatform     `json:"on_platform"`
}

// Cost of the last days.
type Cost struct {
	Menu   Menu        `json:"menu"`
	Days   []DayCost   `json:"days"` // every one, the oldest first
	Models []ModelCost `json:"models"`
	Month  Limit       `json:"month"`
}

// Token of a person.
type Token struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	API          string    `json:"api"`
	MCP          string    `json:"mcp"`
	Security     bool      `json:"security"`
	Everywhere   bool      `json:"everywhere"`
	Repositories []string  `json:"repositories"`
	Budget       float64   `json:"budget"`
	Spent        float64   `json:"spent"`
	Created      time.Time `json:"created"`
	Until        time.Time `json:"until"`
	Holds        bool      `json:"holds"`
}

// Tokens of a person, and the repositories from which they can choose.
type Tokens struct {
	Menu         Menu     `json:"menu"`
	Tokens       []Token  `json:"tokens"`
	Repositories []string `json:"repositories"`
}
