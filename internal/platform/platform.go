// Package platform has what the service needs to know from a platform that hosts repositories. GitHub is the only one so
// far.
package platform

// Groups of people by their role in a repository.
const (
	Maintainers   = "maintainers"
	Collaborators = "collaborators"
	Outside       = "outside"
)

// Pull is a pull request.
type Pull struct {
	Number           int    `json:"number"`
	RepositoryNumber int64  `json:"-"` // of the one that it belongs to, on the platform. 0: not known
	Head             string `json:"head"`
	Base             string `json:"base"`
	BaseBranch       string `json:"base_branch"`
	Title            string `json:"title"`
	Body             string `json:"body"`
	Draft            bool   `json:"draft"`
	Open             bool   `json:"open"`
	Author           string `json:"author"`
	AuthorID         int64  `json:"author_id"`
	Fork             bool   `json:"fork"`     // whether the change comes from another repository, also if that is not known
	Conflict         *bool  `json:"conflict"` // with the target branch, nil: not known (yet), as always in a list
}

// Installed is a repository to which this service has access.
type Installed struct {
	Number int64 // never changes, unlike the name
	Name   string
	Branch string // the default one
}

// Listing of the repositories to which this service has access.
type Listing struct {
	Found  []Installed
	Failed []string // accounts of which some may be missing in Found
	Others []string // accounts that gave access, but that the settings do not name
}

// Access is how git reads a repository.
type Access struct {
	Address string `json:"address"`
	User    string `json:"user"`
	Token   string `json:"token"`
}

// String keeps the token out of logs.
func (a Access) String() string { return a.Address }

// Remark is a comment on one line of the new version of a file, or with line 0 on the whole file.
type Remark struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Post is a comment or review that already stands in a pull request.
type Post struct {
	ID     int64  `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
}

// Placed is a comment on a line of a file. Line is the one it was written for, 0: the whole file.
type Placed struct {
	Post
	Path string `json:"path"`
	Line int    `json:"line"`
}

// Approval of a pull request, also one that does not count any more.
type Approval struct {
	Post
	Commit string `json:"commit"`
	Stands bool   `json:"stands"`
}

// Spoken is a comment in the conversation of a pull request or of an issue.
type Spoken struct {
	Post
	Number   int    `json:"number"` // of the pull request, 0: it belongs to an issue
	AuthorID int64  `json:"author_id"`
	Created  string `json:"created"` // times as the platform writes them, which can be compared as texts
	Updated  string `json:"updated"`
}

// Conversation on a line.
type Conversation struct {
	ID       string `json:"id"`
	Closed   bool   `json:"closed"`
	By       string `json:"by"`       // who has closed it
	Answered bool   `json:"answered"` // whether there is a comment after the first one
}

// Check is how a review appears among the checks of a commit.
type Check struct {
	Status     string `json:"status"`     // "queued", "in_progress" or "completed"
	Conclusion string `json:"conclusion"` // only of a completed one: "success", "neutral" or "skipped". None blocks a merge
	Title      string `json:"title"`
	Summary    string `json:"summary"`
}
