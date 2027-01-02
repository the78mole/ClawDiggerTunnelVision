// Package config reads the settings of the installation and of a reviewed repository.
//
// The file of the installation is trusted. The file .clawdigger.yml of a repository, or .clawdigger/config.yml, comes from
// its target branch. It can change how a review works, but it cannot extend limits, people or the list of allowed models.
//
// Every error names the line, because a typing error must not silently switch off a restriction. Names that this version
// does not know are left out and reported, so that both files can be newer. Only for the limits, they stay errors.
//
// @relation(REV-030, REV-105, REV-136, scope=file)
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
)

const (
	// GitHub is the address of the public one.
	GitHub = "https://github.com"
	// Folder in a repository for its settings and rules.
	Folder = ".clawdigger"
	// MaxOwnRules in characters, of all rules of a repository together. Every review that they fit pays for them.
	MaxOwnRules = 20_000

	maxFile = 100_000 // characters
)

var (
	// Files where the settings of a repository can stand. The first one that exists counts.
	Files = []string{".clawdigger.yml", Folder + "/config.yml"}

	// Principles of clean code by their usual abbreviation. docs/clean-code.md explains them.
	Principles = []string{"DRY", "KISS", "BOO", "FCOI", "IOSP", "RCA", "SLA", "SRP", "SOC", "SCC", "ISP", "DIP", "LSP", "POLA",
		"IHP", "OCP", "TDA", "LOD", "IRD", "YAGNI", "COMP"}

	// Packs are additional rules for special fields. Each has to be switched on.
	Packs = []string{"kicad", "vhdl", "embedded", "freertos", "arduino", "automotive", "ears", "sophist", "incose", "iso29148", "openssf"}

	// Generated are files that programs write. They are not reviewed.
	Generated = []string{"**/*.lock", "**/package-lock.json", "**/npm-shrinkwrap.json", "**/pnpm-lock.yaml", "**/go.sum",
		"**/gradle.lockfile", "**/.terraform.lock.hcl", "**/packages.lock.json", "**/Package.resolved", "**/*.min.js", "**/*.min.css", "**/*.map"}

	// NotApproved are files whose change only a person may approve: what a merge cannot take back, and what decides about
	// checks and reviews.
	NotApproved = []string{".github/**", "CODEOWNERS", "docs/CODEOWNERS", ".clawdigger.yml", Folder + "/**", "**/migrations/**", "**/*.sql", "**/*.tf"}

	groups = []string{"maintainers", "collaborators", "outside"}
)

// principleRules are the rules of the principles in the review rules for clean code.
var principleRules = map[string]string{
	"DRY": "CC-RED-01", "KISS": "CC-RED-02", "BOO": "CC-RED-03", "FCOI": "CC-RED-04", "IOSP": "CC-RED-05", "RCA": "CC-RED-06",
	"SLA": "CC-ORA-01", "SRP": "CC-ORA-02", "SOC": "CC-ORA-03", "SCC": "CC-ORA-04", "ISP": "CC-YEL-01", "DIP": "CC-YEL-02",
	"LSP": "CC-YEL-03", "POLA": "CC-YEL-04", "IHP": "CC-YEL-05", "OCP": "CC-GRN-01", "TDA": "CC-GRN-02", "LOD": "CC-GRN-03",
	"IRD": "CC-BLU-01", "YAGNI": "CC-BLU-02", "COMP": "CC-BLU-03",
}

// RuleOf gives the ID of the rule for a principle.
func RuleOf(principle string) string { return principleRules[principle] }

// PrincipleOf is the abbreviation of the principle behind a clean code remark, empty for everything else. The model writes the
// rule, and sometimes adds its name to the ID.
//
// @relation(REV-101, scope=function)
func PrincipleOf(kind, rule string) string {
	if kind == "clean_code" {
		id := characters.First(characters.Strip(rule), len("CC-RED-01"))
		for name, known := range principleRules {
			if known == id {
				return name
			}
		}
	}
	return ""
}

// Account of a person, by its number or by its name in lower case. Only one of them is set.
type Account struct {
	Number int64
	Name   string
}

// MarshalJSON writes the number or the name.
func (a Account) MarshalJSON() ([]byte, error) {
	if a.Number != 0 {
		return json.Marshal(a.Number)
	}
	return json.Marshal(a.Name)
}

// OwnRules is a file with rules that belongs to the reviewed repository.
type OwnRules struct {
	Path string   `json:"path"`
	Only []string `json:"only"` // patterns of files without which it does not matter, empty: it goes with every change
	Text string   `json:"text"` // from the target branch, see WithOwnRules
}

// StatusNames are what the requirements of a repository call the stages that the service knows. Upper and lower case are
// the same. A requirement whose status is not listed is not judged.
type StatusNames struct {
	Proposed    []string `json:"proposed"`
	Agreed      []string `json:"agreed"`
	Implemented []string `json:"implemented"`
	Verified    []string `json:"verified"`
}

var stages = []struct {
	name string
	of   func(*StatusNames) *[]string
}{
	{"proposed", func(s *StatusNames) *[]string { return &s.Proposed }},
	{"agreed", func(s *StatusNames) *[]string { return &s.Agreed }},
	{"implemented", func(s *StatusNames) *[]string { return &s.Implemented }},
	{"verified", func(s *StatusNames) *[]string { return &s.Verified }},
}

// with the lists of a file. A name in them leaves the lists that the file does not have.
func (s StatusNames) with(found block) StatusNames {
	given := statusIn(found)
	for _, stage := range stages {
		to := stage.of(&s)
		if _, ok := found[stage.name]; ok {
			set(to, found, stage.name)
			continue
		}
		*to = slices.DeleteFunc(slices.Clone(*to), func(name string) bool { return containsFold(given, name) })
	}
	return s
}

// statusIn are all names that a file gives to the stages.
func statusIn(found block) (names []string) {
	for _, stage := range stages {
		more, _ := found[stage.name].([]string)
		names = append(names, more...)
	}
	return names
}

func containsFold(names []string, name string) bool {
	name = characters.Fold(name)
	return slices.ContainsFunc(names, func(other string) bool { return characters.Fold(other) == name })
}

// ScopeLimits say from when on a marker that links code to a requirement covers too much or too little.
type ScopeLimits struct {
	MaxUIDs      int `json:"max_uids"`      // at one function, or for a whole file
	MaxPlaces    int `json:"max_places"`    // in the code for one requirement, without tests
	LongFunction int `json:"long_function"` // lines up to which a block in a function makes no sense
	MinBlock     int `json:"min_block"`     // lines
	MinShare     int `json:"min_share"`     // percent of the functions of a class or file that serve the requirement
}

// Review is what a repository can change.
type Review struct {
	Enabled     bool       `json:"enabled"`
	Language    string     `json:"language"` // only the repository can change it
	Model       string     `json:"model"`
	Effort      string     `json:"effort"`
	CleanCode   bool       `json:"clean_code"`
	Principles  []string   `json:"principles"`
	Ignore      []string   `json:"ignore"`
	NeedParent  []string   `json:"need_parent"` // patterns of UIDs, nil: judged by the other requirements
	Batch       []string   `json:"batch"`       // whose automatic reviews use the Batch API
	AfterPush   bool       `json:"after_push"`
	Rules       []string   `json:"rules"` // names of Packs
	OwnRules    []OwnRules `json:"own_rules"`
	Approve     bool       `json:"approve"`
	NotApproved []string   `json:"not_approved"`
	Overruled   string     `json:"overruled"` // a second settings file in the repository, which has no effect

	CheckStatus bool        `json:"check_status"` // whether the status of requirements has to fit the change
	StatusNames StatusNames `json:"status_names"`
	CheckScope  bool        `json:"check_scope"` // whether markers have to cover a sensible amount of code
	ScopeLimits ScopeLimits `json:"scope_limits"`

	OnlyPeopleApprove bool      `json:"only_people_approve"` // an unknown entry may forbid approvals, whatever Approve says
	Unknown           []Unknown `json:"unknown"`             // entries that were left out
}

// Limits in dollars.
type Limits struct {
	FiveHours     money.Money `json:"five_hours"`
	Week          money.Money `json:"week"`
	Month         money.Money `json:"month"`
	MonthStartsOn int         `json:"month_starts_on"`
	Hard          []string    `json:"hard"`
}

// GitHubSignIn says who may sign in to the web page with GitHub.
type GitHubSignIn struct {
	ClientID         string    `json:"client_id"`
	ClientSecretFile string    `json:"client_secret_file"`
	Accounts         []Account `json:"accounts"`
}

// PasswordSignIn is a name with a password for the web page.
type PasswordSignIn struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}

// Settings are what only the installation decides.
type Settings struct {
	URL          string   `json:"url"` // of the web page of GitHub, without a slash at the end
	AppID        int64    `json:"app_id"`
	AppKeyFile   string   `json:"-"` // only the broker reads the keys
	ModelKeyFile string   `json:"-"`
	Accounts     []string `json:"accounts"` // whose repositories the GitHub App may reach, in lower case
	Repositories []string `json:"repositories"`
	Publish      []string `json:"publish"` // repositories in which the service writes comments
	GuideModel   string   `json:"guide_model"`
	DeepModel    string   `json:"deep_model"`
	Models       []string `json:"models"`

	Data     string `json:"data"`
	Control  string `json:"control"` // what a person has set on the web page
	Lists    string `json:"lists"`
	Wake     string `json:"wake"`
	Actions  string `json:"actions"`
	Tokens   string `json:"tokens"`
	Broker   string `json:"broker"`
	Checkers string `json:"checkers"`
	Engines  string `json:"engines"` // has a folder with a socket for every container that reviews
	Desk     string `json:"desk"`    // has folders with the sockets on which the service takes orders
	Mirrors  string `json:"mirrors"`

	ReviewsAtOnce        int    `json:"reviews_at_once"`
	PollSeconds          int    `json:"poll_seconds"`
	QuietMinutes         int    `json:"quiet_minutes"`
	QuietMinutesAnswered int    `json:"quiet_minutes_answered"` // once every open finding has an answer
	WholeStart           string `json:"whole_start"`

	Authors  []string  `json:"authors"`
	Allow    []Account `json:"allow"`
	Block    []Account `json:"block"`
	Commands []string  `json:"commands"` // groups that may write commands in comments
	Deep     []string  `json:"deep"`     // groups that may also start a deep review

	WebNames       []string        `json:"web_names"` // besides the IP address
	APINames       []string        `json:"api_names"`
	WebAddress     string          `json:"web_address"`
	GitHubSignIn   *GitHubSignIn   `json:"github_sign_in"`
	Password       *PasswordSignIn `json:"password"`
	OpenToEveryone bool            `json:"open_to_everyone"` // the web page works without a sign-in

	Limits  Limits    `json:"limits"`
	Review  Review    `json:"review"`
	Unknown []Unknown `json:"unknown"` // entries of the file that were left out
}

// MaxAtOnce is how many containers for reviews compose.yml has.
//
// @relation(REV-905, scope=line)
const MaxAtOnce = 4

// Defaults of a review, where neither the installation nor the repository says something else.
func Defaults() Review {
	return Review{Enabled: true, Language: "English", Model: "claude-sonnet-5-6", Effort: "medium", CleanCode: true,
		Principles: Principles, Ignore: Generated, Batch: []string{"outside"}, AfterPush: true, Rules: []string{"openssf"},
		OwnRules: []OwnRules{}, NotApproved: NotApproved, Unknown: []Unknown{}, ScopeLimits: ScopeLimits{3, 5, 40, 5, 80},
		StatusNames: StatusNames{[]string{"Proposed", "Draft"}, []string{"Agreed", "Approved", "Accepted"}, []string{"Implemented"},
			[]string{"Verified"}}}
}

var (
	glob       = pattern(`[^:/].*`, "a pattern relative to the repository, such as docs/**") // git gives a colon a meaning
	anyGroup   = list[string](choice(groups...), 0)
	repository = pattern(`[A-Za-z0-9-]{1,100}/[A-Za-z0-9._-]{1,100}`, "a repository as owner/name")
	packs      = choice(Packs...)

	ofReview = []setting{
		{"language", pattern(`[A-Za-z][A-Za-z ()-]{1,39}`, "the English name of a language")},
		{"effort", choice(model.Efforts...)},
		{"clean_code", mapping([]setting{{"enabled", truth}, {"principles", list[string](choice(Principles...), 1)}})},
		{"ignore", list[string](glob, 0)},
		{"requirements", mapping([]setting{{"need_parent", list[string](pattern(`\S+`, "a pattern of UIDs, such as SYS-*"), 0)}, {"status", status},
			{"scope", mapping([]setting{{"enabled", truth}, {"max_uids", integer(1, 100)}, {"max_places", integer(1, 1000)},
				{"long_function", integer(1, 10_000)}, {"min_block", integer(1, 1000)}, {"min_share", integer(1, 100)}})}})},
		{"batch", anyGroup},
		{"after_push", truth},
		{"rules", list[string](packs, 0)},
		{"approve", mapping([]setting{{"enabled", truth}, {"not_files", list[string](glob, 0)}})},
	}

	ofInstallation = mapping([]setting{
		{"github", mapping([]setting{
			{"app_id", integer(1, 1e12)}, {"private_key_file", text},
			{"url", pattern(`https://[A-Za-z0-9.-]+(:[0-9]+)?`, "an address such as https://github.example.com, without a path")},
			{"accounts", list[string](pattern(`[A-Za-z0-9-]{1,100}`, "the name of an account"), 0)},
		}, "app_id", "private_key_file")},
		{"anthropic", mapping([]setting{{"api_key_file", text}}, "api_key_file")},
		{"repositories", list[string](repository, 1)},
		{"publish", list[string](repository, 0)},
		{"guide", mapping([]setting{{"model", choice(slices.Concat(model.Small, model.Names)...)}})},
		{"deep", mapping([]setting{{"model", choice(model.Names...)}})},
		{"data", text}, {"control", text}, {"lists", text}, {"wake", text}, {"tokens", text}, {"actions", text},
		{"broker", text}, {"checkers", text}, {"engines", text}, {"desk", text}, {"mirrors", text},
		{"reviews_at_once", integer(1, MaxAtOnce)},
		{"poll_seconds", integer(20, 3600)},
		{"quiet_minutes", integer(0, 1440)},
		{"quiet_minutes_answered", integer(0, 1440)},
		{"whole_repository", mapping([]setting{{"start_at", clockTime}})},
		{"people", mapping([]setting{{"authors", anyGroup}, {"allow", list[Account](account, 0)}, {"block", list[Account](account, 0)},
			{"commands", anyGroup}, {"deep", anyGroup}})},
		{"models", list[string](choice(model.Names...), 1)},
		{"limits", mapping([]setting{{"five_hours", dollars}, {"week", dollars}, {"month", dollars},
			{"month_starts_on", integer(1, 28)}, {"hard", list[string](choice("five_hours", "week", "month"), 0)}})},
		{"review", mapping(append(slices.Clone(ofReview), setting{"model", choice(model.Names...)}))},
		{"api", mapping([]setting{{"names", list[string](pattern(`[a-z0-9.-]+`, "a name such as clawdigger-api.lan"), 0)}})},
		{"web", mapping([]setting{
			{"names", list[string](pattern(`[a-z0-9.-]+`, "a name such as clawdigger.lan"), 0)},
			{"address", pattern(`https?://[a-z0-9.-]+(:[0-9]+)?`, "an address such as https://clawdigger.example.com, without a path")},
			{"open_to_everyone", truth},
			{"sign_in", mapping([]setting{
				{"github", mapping([]setting{
					{"client_id", pattern(`[A-Za-z0-9._-]+`, "the client ID of the GitHub App")},
					{"client_secret_file", text}, {"accounts", list[Account](account, 1)},
				}, "client_id", "client_secret_file", "accounts")},
				{"password", mapping([]setting{
					{"name", pattern(`\S{1,50}`, "a name without spaces")},
					{"hash", pattern(`v1:[A-Za-z0-9_-]{22}==:[A-Za-z0-9_-]{43}=`, "the output of: clawdigger password")},
				}, "hash")},
			})},
		})},
	}, "github", "repositories")

	ofOwnRules = mapping([]setting{
		{"file", matching(isRuleFile, fmt.Sprintf("a Markdown file below %[1]s/rules, such as %[1]s/rules/api.md", Folder))},
		{"paths", list[string](glob, 1)},
	}, "file")
)

var ofStatus = func() check {
	settings := []setting{{"enabled", truth}}
	for _, stage := range stages {
		settings = append(settings, setting{stage.name, list[string](text, 0)})
	}
	return mapping(settings)
}()

func status(node *yaml.Node) (any, error) {
	found, err := ofStatus(node)
	if err != nil {
		return nil, err
	}
	names := statusIn(found.(block))
	for i, name := range names {
		if containsFold(names[i+1:], name) {
			return nil, fail(node, "the status '%s' is listed twice", characters.Lower(characters.Fold(name)))
		}
	}
	return found, nil
}

func isRuleFile(path string) bool {
	rest, below := strings.CutPrefix(path, Folder+"/rules/")
	if !below || !regexp.MustCompile(`[^/]\.md$`).MatchString(rest) {
		return false
	}
	return !slices.ContainsFunc(strings.Split(rest, "/"), func(part string) bool { return part == "." || part == ".." })
}

// rules are names of Packs, and files with rules of the repository.
func rules(node *yaml.Node) (any, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, fail(node, "expected a list")
	}
	names, own := []string{}, []OwnRules{}
	files := map[string]bool{}
	for _, item := range node.Content {
		if item.Kind != yaml.MappingNode {
			name, err := packs(item)
			if err != nil {
				return nil, err
			}
			names = append(names, name.(string))
			continue
		}
		if keys := namesIn(item); !slices.Contains(keys, "file") && slices.ContainsFunc(keys, func(name string) bool { return name != "paths" }) {
			return nil, unknown(item, "unknown kind of rules, expected a name or a file")
		}
		value, err := ofOwnRules(item)
		if err != nil {
			return nil, err
		}
		one := OwnRules{Path: value.(block)["file"].(string), Only: []string{}}
		set(&one.Only, value.(block), "paths")
		if files[one.Path] {
			return nil, fail(item, "%s is listed twice", one.Path)
		}
		files[one.Path] = true
		own = append(own, one)
	}
	return block{"packs": unique(names), "own": own}, nil
}

func namesIn(node *yaml.Node) []string {
	names := []string{}
	for i := 0; i < len(node.Content); i += 2 {
		names = append(names, node.Content[i].Value)
	}
	return names
}

func (r Review) with(found block) Review {
	set(&r.Enabled, found, "enabled")
	set(&r.Language, found, "language")
	set(&r.Model, found, "model")
	set(&r.Effort, found, "effort")
	set(&r.CleanCode, found.in("clean_code"), "enabled")
	set(&r.Principles, found.in("clean_code"), "principles")
	set(&r.NeedParent, found.in("requirements"), "need_parent")
	if status := found.in("requirements").in("status"); len(status) > 0 {
		set(&r.CheckStatus, status, "enabled")
		r.StatusNames = r.StatusNames.with(status)
	}
	scope := found.in("requirements").in("scope")
	set(&r.CheckScope, scope, "enabled")
	set(&r.ScopeLimits.MaxUIDs, scope, "max_uids")
	set(&r.ScopeLimits.MaxPlaces, scope, "max_places")
	set(&r.ScopeLimits.LongFunction, scope, "long_function")
	set(&r.ScopeLimits.MinBlock, scope, "min_block")
	set(&r.ScopeLimits.MinShare, scope, "min_share")
	set(&r.Batch, found, "batch")
	set(&r.AfterPush, found, "after_push")
	set(&r.Rules, found, "rules")
	set(&r.Rules, found.in("rules"), "packs")
	set(&r.OwnRules, found.in("rules"), "own")
	set(&r.Approve, found.in("approve"), "enabled")
	set(&r.NotApproved, found.in("approve"), "not_files")
	if slices.Contains(r.NotApproved, Files[0]) { // lists from before there was the folder mean it, too
		r.NotApproved = unique(append(slices.Clone(r.NotApproved), Folder+"/**"))
	}
	var ignore []string
	set(&ignore, found, "ignore")
	r.Ignore = unique(slices.Concat(r.Ignore, ignore)) // so that generated files stay excluded
	return r
}

var (
	aboutApproval = regexp.MustCompile(`^(review\.)?approve\b`)
	aboutLimits   = regexp.MustCompile(`^limits\b`)
)

// closed lets only people approve if one of the entries may forbid an approval.
func (r Review) closed(left []Unknown) Review {
	if slices.ContainsFunc(left, func(one Unknown) bool { return one.IsAboutApprovals() }) {
		r.OnlyPeopleApprove = true
	}
	return r
}

// Load reads the file of the installation.
func Load(path string) (Settings, error) {
	file, err := os.Open(path)
	if err != nil {
		return Settings{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4*maxFile+1))
	if err != nil {
		return Settings{}, err
	}
	found, err := Parse(string(data))
	if err != nil {
		return Settings{}, fmt.Errorf("%s, %w", path, err)
	}
	return found, nil
}

// Parse reads the text of the file of the installation.
func Parse(text string) (Settings, error) {
	found, left, exists, err := read(text, ofInstallation)
	if err != nil {
		return Settings{}, err
	}
	if !exists {
		return Settings{}, errors.New("line 1: the file is empty")
	}
	for _, one := range left { // nobody should find out from the bill that one of them had no effect
		if aboutLimits.MatchString(one.Name) {
			return Settings{}, fmt.Errorf("line %d: unknown entry for the limits: %s", one.Line, one.Name)
		}
	}
	s := Settings{URL: GitHub, GuideModel: "claude-haiku-5-5", DeepModel: "claude-opus-5-6", Data: "/data", Control: "/control",
		Lists: "/lists", Wake: "/wake", Actions: "/actions", Tokens: "/tokens", Broker: "/run/broker/broker.sock",
		Engines: "/run/engines", Desk: "/run/desk", Mirrors: "/mirrors", ReviewsAtOnce: 2, PollSeconds: 60, QuietMinutes: 5, QuietMinutesAnswered: 1, WholeStart: "04:00", Authors: []string{"maintainers"},
		Allow: []Account{}, Block: []Account{}, Commands: []string{"maintainers"}, Deep: []string{"maintainers"},
		Publish: []string{}, Unknown: left, WebNames: []string{}, APINames: []string{},
		Limits: Limits{6 * money.Dollar, 23 * money.Dollar, 100 * money.Dollar, 1, []string{}}}

	github := found.in("github")
	s.AppID = int64(github["app_id"].(int))
	set(&s.AppKeyFile, github, "private_key_file")
	set(&s.URL, github, "url")
	set(&s.ModelKeyFile, found.in("anthropic"), "api_key_file")
	set(&s.Repositories, found, "repositories")
	set(&s.Accounts, github, "accounts")
	s.Accounts = accounts(s.Accounts, s.Repositories)
	set(&s.Publish, found, "publish")
	for _, name := range s.Publish {
		if !slices.Contains(s.Repositories, name) {
			return Settings{}, fmt.Errorf("publish: %s is missing in the list of repositories", name)
		}
	}
	for to, name := range map[*string]string{&s.Data: "data", &s.Control: "control", &s.Lists: "lists", &s.Wake: "wake",
		&s.Actions: "actions", &s.Tokens: "tokens", &s.Broker: "broker", &s.Checkers: "checkers",
		&s.Engines: "engines", &s.Desk: "desk", &s.Mirrors: "mirrors"} {
		set(to, found, name)
	}
	set(&s.ReviewsAtOnce, found, "reviews_at_once")
	set(&s.PollSeconds, found, "poll_seconds")
	set(&s.QuietMinutes, found, "quiet_minutes")
	set(&s.QuietMinutesAnswered, found, "quiet_minutes_answered")
	set(&s.WholeStart, found.in("whole_repository"), "start_at")

	people := found.in("people")
	set(&s.Authors, people, "authors")
	set(&s.Allow, people, "allow")
	set(&s.Block, people, "block")
	set(&s.Commands, people, "commands")
	set(&s.Deep, people, "deep")

	given := found.in("limits")
	set(&s.Limits.FiveHours, given, "five_hours")
	set(&s.Limits.Week, given, "week")
	set(&s.Limits.Month, given, "month")
	set(&s.Limits.MonthStartsOn, given, "month_starts_on")
	set(&s.Limits.Hard, given, "hard")

	set(&s.GuideModel, found.in("guide"), "model")
	set(&s.DeepModel, found.in("deep"), "model")
	delete(found.in("review"), "language") // older versions had it, only the repository decides
	s.Review = Defaults().with(found.in("review")).closed(left)
	s.Models = []string{s.Review.Model}
	set(&s.Models, found, "models")
	modelLeft := slices.ContainsFunc(left, func(one Unknown) bool { return strings.HasPrefix(one.Name, "review.model:") })
	if modelLeft && !slices.Contains(s.Models, s.Review.Model) {
		s.Review.Model = s.Models[0] // the default is not allowed here
	}
	if !slices.Contains(s.Models, s.Review.Model) {
		return Settings{}, fmt.Errorf("review.model %s is missing in the list of models", s.Review.Model)
	}
	set(&s.APINames, found.in("api"), "names")
	return s, s.web(found.in("web"))
}

// accounts are those that the settings name, and the owners of the repositories there.
//
// @relation(REV-906, scope=function)
func accounts(named, repositories []string) []string {
	all := []string{}
	for _, one := range slices.Concat(named, repositories) {
		owner, _, _ := strings.Cut(strings.ToLower(one), "/")
		all = append(all, owner)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

func (s *Settings) web(found block) error {
	set(&s.WebNames, found, "names")
	set(&s.WebAddress, found, "address")
	set(&s.OpenToEveryone, found, "open_to_everyone")
	if s.WebAddress != "" {
		address, err := url.Parse(s.WebAddress)
		if err != nil {
			return errors.New("web.address is no address")
		}
		s.WebNames = append(slices.Clone(s.WebNames), address.Hostname())
	}
	if _, given := found["sign_in"]; !given {
		return nil
	}
	if s.OpenToEveryone { // nobody can say which of the two was meant
		return errors.New("web.open_to_everyone and web.sign_in exclude each other")
	}
	github, password := found.in("sign_in").in("github"), found.in("sign_in").in("password")
	if github == nil && password == nil { // an empty block must not leave the page open
		return errors.New("web.sign_in needs github, password or both")
	}
	if github != nil {
		if s.WebAddress == "" {
			return errors.New("web.sign_in.github needs web.address, because GitHub sends people back to it")
		}
		s.GitHubSignIn = &GitHubSignIn{}
		set(&s.GitHubSignIn.ClientID, github, "client_id")
		set(&s.GitHubSignIn.ClientSecretFile, github, "client_secret_file")
		set(&s.GitHubSignIn.Accounts, github, "accounts")
	}
	if password != nil {
		s.Password = &PasswordSignIn{Name: "admin"}
		set(&s.Password.Name, password, "name")
		set(&s.Password.Hash, password, "hash")
	}
	return nil
}

// ForRepository gives the settings for one repository. text is its file path from the target branch.
//
// @relation(REV-111, REV-112, scope=function)
func (s Settings) ForRepository(path, text string) (Review, error) {
	allowed := slices.Clone(ofReview)
	allowed[slices.IndexFunc(allowed, func(one setting) bool { return one.name == "rules" })].check = rules
	allowed = slices.Concat([]setting{{"enabled", truth}}, allowed, []setting{{"model", s.allowed}})
	found, left, exists, err := read(text, mapping(allowed))
	if err != nil {
		return Review{}, fmt.Errorf("%s, %w", path, err)
	}
	if !exists {
		return s.Review, nil
	}
	review := s.Review.with(found).closed(slices.Concat(s.Unknown, left))
	review.Unknown = left
	return review, nil
}

// allowed checks a model that a repository chooses. Only the installation can allow others.
//
// @relation(REV-111, scope=function)
func (s Settings) allowed(node *yaml.Node) (any, error) {
	value, err := choice(model.Names...)(node)
	if err == nil && !slices.Contains(s.Models, value.(string)) {
		return nil, fail(node, "the installation does not allow %s, possible: %s", value, strings.Join(s.Models, ", "))
	}
	return value, err
}

// WithOwnRules adds the texts of the rules. read gives a file of the target branch, and whether there is one. A missing
// file is an error, because otherwise nobody would notice that its rules do not hold.
func (r Review) WithOwnRules(read func(path string) (text string, exists bool, err error)) (Review, error) {
	size := 0
	r.OwnRules = slices.Clone(r.OwnRules)
	for i, own := range r.OwnRules {
		text, exists, err := read(own.Path)
		text = strings.TrimSpace(text)
		switch {
		case err != nil:
			return Review{}, fmt.Errorf("%s: %w", own.Path, err)
		case !exists:
			return Review{}, fmt.Errorf("%s: the file with rules does not exist", own.Path)
		case !utf8.ValidString(text):
			return Review{}, fmt.Errorf("%s: the file is not UTF-8", own.Path)
		case text == "":
			return Review{}, fmt.Errorf("%s: the file with rules is empty", own.Path)
		}
		r.OwnRules[i].Text = text
		size += utf8.RuneCountInString(text)
	}
	if size > MaxOwnRules {
		return Review{}, fmt.Errorf("%s/rules: the rules have %d characters, at most %d are possible", Folder, size, MaxOwnRules)
	}
	return r, nil
}
