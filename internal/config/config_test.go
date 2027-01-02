package config

// @relation(REV-030, REV-105, REV-136, scope=file)

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
)

const good = "github: {app_id: 7, private_key_file: /k}\nanthropic: {api_key_file: /m}\nrepositories: [a/b, c/D]\n"

type oneCase struct {
	Text     string
	Error    string
	Settings any
}

// compare what was found with a case. The cases in testdata were written by the last version in Python. They are fixed examples now and
// must not change.
func compare(t *testing.T, one oneCase, found any, err error) {
	t.Helper()
	switch {
	case one.Error == "syntax":
		if err == nil {
			t.Errorf("%.90q: accepted, although it is no YAML", one.Text)
		}
	case one.Error != "":
		if err == nil || err.Error() != one.Error {
			t.Errorf("%.90q:\n  %v\ninstead of\n  %s", one.Text, err, one.Error)
		}
	case err != nil:
		t.Errorf("%.90q: %v", one.Text, err)
	default:
		text, err := json.Marshal(found)
		if err != nil {
			t.Fatal(err)
		}
		var same any
		if err := json.Unmarshal(text, &same); err != nil {
			t.Fatal(err)
		}
		if got, want := clean(same), clean(one.Settings); !reflect.DeepEqual(got, want) {
			for name, value := range want.(map[string]any) {
				if other := got.(map[string]any)[name]; !reflect.DeepEqual(other, value) {
					t.Errorf("%.90q: %s is %v instead of %v", one.Text, name, other, value)
				}
			}
			for name := range got.(map[string]any) {
				if _, known := want.(map[string]any)[name]; !known {
					t.Errorf("%s is not in the cases", name)
				}
			}
		}
	}
}

// clean makes an absent file name look the same in both.
func clean(value any) any {
	if found, ok := value.(map[string]any); ok && found["checkers"] == nil && found["app_id"] != nil {
		found["checkers"] = ""
	}
	if found, ok := value.(map[string]any); ok && found["app_id"] != nil {
		delete(found, "accounts") // newer than the cases
	}
	return value
}

func TestReadsAsRecorded(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Installation, Repository []oneCase
		Base                     string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases.Installation) < 100 || len(cases.Repository) < 50 {
		t.Fatal("cases are missing")
	}
	for _, one := range cases.Installation {
		found, err := Parse(one.Text)
		one.Error = strings.Replace(one.Error, "private_key_file, url", "private_key_file, url, accounts", 1) // newer than the cases
		compare(t, one, found, err)
	}
	base, err := Parse(cases.Base)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(base)
	for _, one := range cases.Repository {
		found, err := base.ForRepository(Files[0], one.Text)
		compare(t, one, found, err)
	}
	if after, _ := json.Marshal(base); string(before) != string(after) {
		t.Error("a repository has changed the settings of the installation")
	}
}

// @relation(REV-906, scope=function)
func TestAccounts(t *testing.T) {
	for named, want := range map[string][]string{"": {"a", "c"}, ", accounts: []": {"a", "c"}, ", accounts: [Org-1, A, org-1]": {"a", "c", "org-1"}} {
		found, err := Parse(strings.Replace(good, "/k}", "/k"+named+"}", 1))
		if err != nil || !reflect.DeepEqual(found.Accounts, want) {
			t.Errorf("%s: %v %v", named, found.Accounts, err)
		}
	}
	for _, wrong := range []string{"[a/b]", "['*']", "['']", "a", "[7]"} {
		if found, err := Parse(strings.Replace(good, "/k}", "/k, accounts: "+wrong+"}", 1)); err == nil && !reflect.DeepEqual(found.Accounts, []string{"a", "c"}) {
			t.Errorf("%s gives access to %v", wrong, found.Accounts)
		}
	}
}

func TestOnlyForTheBroker(t *testing.T) {
	found, err := Parse(good)
	if err != nil || found.AppKeyFile != "/k" || found.ModelKeyFile != "/m" {
		t.Error(found.AppKeyFile, found.ModelKeyFile, err)
	}
	if text, _ := json.Marshal(found); strings.Contains(string(text), `"/k"`) || strings.Contains(string(text), `"/m"`) {
		t.Error("the places of the keys can get into a log")
	}
}

func TestFilesWithoutACase(t *testing.T) {
	for name, text := range map[string]string{
		"too long": good + strings.Repeat("#", maxFile), "no UTF-8": good + "# \xff", "deep": strings.Repeat("[", 20_000),
		"alias as a repository": good + "x: &x [a/b]\npublish: *x\n",
	} {
		if _, err := Parse(text); err == nil || !strings.HasPrefix(err.Error(), "line ") {
			t.Error(name, err)
		}
	}
	path := filepath.Join(t.TempDir(), "x.yml")
	if _, err := Load(path); err == nil {
		t.Error("a missing file")
	}
	if err := os.WriteFile(path, []byte("a: 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.HasPrefix(err.Error(), path+", line 1: ") {
		t.Error(err)
	}
}

// A search through the whole list for every value would take hours here.
func TestLongLists(t *testing.T) {
	values := make([]int, 2_000_000)
	for i := range values {
		values[i] = i % 1_500_000
	}
	if found := unique(values); len(found) != 1_500_000 || found[1_499_999] != 1_499_999 {
		t.Error(len(found))
	}
	base, _ := Parse(good)
	var file strings.Builder
	for i := range maxUnknown {
		fmt.Fprintf(&file, "u%d: 1\n", i)
	}
	found, err := base.ForRepository(Files[0], file.String()+"ignore: ["+strings.Repeat("x, y, ", 1000)+"]\n")
	if err != nil || len(found.Ignore) != len(Generated)+2 || len(found.Unknown) != maxUnknown {
		t.Error(len(found.Ignore), len(found.Unknown), err)
	}
}

func TestOwnRules(t *testing.T) {
	base, _ := Parse(good)
	review, err := base.ForRepository(Files[1], "rules: [{file: .clawdigger/rules/a.md}, {file: .clawdigger/rules/b.md, paths: [x]}]")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{".clawdigger/rules/a.md": " one \n", ".clawdigger/rules/b.md": "two"}
	read := func(path string) (string, bool, error) {
		text, ok := files[path]
		return text, ok, nil
	}
	found, err := review.WithOwnRules(read)
	if err != nil || found.OwnRules[0].Text != "one" || found.OwnRules[1].Text != "two" || found.OwnRules[1].Only[0] != "x" {
		t.Error(found.OwnRules, err)
	}
	if review.OwnRules[0].Text != "" {
		t.Error("changed the settings that others use")
	}
	for text, want := range map[string]string{" \n": "is empty", "\xff": "not UTF-8", strings.Repeat("ü", MaxOwnRules-2): "20001 characters"} {
		files[".clawdigger/rules/b.md"] = text
		if _, err := review.WithOwnRules(read); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.9q: %v", text, err)
		}
	}
	files[".clawdigger/rules/b.md"] = strings.Repeat("ü", MaxOwnRules-3)
	if _, err := review.WithOwnRules(read); err != nil {
		t.Error("the longest possible rules:", err)
	}
	delete(files, ".clawdigger/rules/b.md")
	if _, err := review.WithOwnRules(read); err == nil || !strings.Contains(err.Error(), "b.md: the file with rules does not exist") {
		t.Error(err)
	}
	down := errors.New("down")
	if _, err := review.WithOwnRules(func(string) (string, bool, error) { return "", false, down }); !errors.Is(err, down) {
		t.Error(err)
	}
}

// @relation(REV-016, REV-109, scope=function)
func TestChoiceOfModels(t *testing.T) {
	found, err := Parse(good + "review: {model: claude-sonnet-5-5}\ndeep: {model: claude-opus-5-5}\nguide: {model: claude-sonnet-5-6}\n")
	if err != nil || found.Review.Model != "claude-sonnet-5-5" || found.DeepModel != "claude-opus-5-5" || found.GuideModel != "claude-sonnet-5-6" {
		t.Error(found.Review.Model, found.DeepModel, found.GuideModel, err)
	}
	defaults, _ := Parse(good)
	for _, name := range slices.Concat(model.Names, model.Small, []string{"claude-next-9", "gpt"}) {
		found, err := Parse(good + fmt.Sprintf("models: [%[1]s, %[2]s]\nreview: {model: %[1]s}\ndeep: {model: %[1]s}\nguide: {model: %[1]s}\n", name, defaults.Review.Model))
		if err != nil {
			t.Error(name, err)
			continue
		}
		large, guide := slices.Contains(model.Names, name), slices.Contains(slices.Concat(model.Names, model.Small), name)
		for _, one := range []struct {
			what, got, otherwise string
			possible             bool
		}{{"review", found.Review.Model, defaults.Review.Model, large}, {"deep", found.DeepModel, defaults.DeepModel, large}, {"guide", found.GuideModel, defaults.GuideModel, guide}} {
			if want := map[bool]string{true: name, false: one.otherwise}[one.possible]; one.got != want {
				t.Errorf("%s: %s instead of %s", one.what, one.got, want)
			}
			if cost, err := model.Cost(one.got, model.Usage{Output: 1000}, false); cost <= 0 || err != nil {
				t.Errorf("%s has no price, so it does not count for the limits: %v", one.got, err)
			}
		}
		if slices.Contains(found.Models, name) != large || len(found.Unknown) == 0 != large {
			t.Error(name, found.Models, found.Unknown)
		}
	}
}

// What only the installation decides stays as it is, whatever stands in the file of a repository.
//
// @relation(REV-111, scope=function)
func TestRepositoryOnlyNarrows(t *testing.T) {
	base, err := Parse(good + "models: [claude-sonnet-5-6, claude-opus-5-5]\nlimits: {week: 5, hard: [week]}\npeople: {allow: [7], block: [troll]}\n")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(base)
	plain, _ := base.ForRepository(Files[0], "")
	for _, entry := range []string{"limits: {week: 1000}", "limits: {hard: []}", "people: {allow: [1]}", "people: {commands: [outside]}", "people: {block: []}", "models: [claude-fable-5-2]", "deep: {model: claude-fable-5-2}",
		"publish: [c/D]", "repositories: [x/y]", "web: {open_to_everyone: true}"} {
		found, err := base.ForRepository(Files[0], entry)
		if err != nil || len(found.Unknown) != 1 {
			t.Errorf("%s: %v %v", entry, found.Unknown, err)
			continue
		}
		if found.Unknown = plain.Unknown; !reflect.DeepEqual(found, plain) {
			t.Errorf("%s has an effect: %+v", entry, found)
		}
	}
	for name, allowed := range map[string]bool{"claude-sonnet-5-6": true, "claude-opus-5-5": true, "claude-opus-5-6": false, "claude-fable-5-2": false} {
		if found, err := base.ForRepository(Files[0], "model: "+name); (err == nil) != allowed || allowed && found.Model != name {
			t.Error(name, found.Model, err)
		}
	}
	if found, err := base.ForRepository(Files[0], "enabled: false"); err != nil || found.Enabled {
		t.Error("a repository cannot switch the reviews off", err)
	}
	if after, _ := json.Marshal(base); string(before) != string(after) {
		t.Error("a repository has changed the settings of the installation")
	}
}

// @relation(REV-112, scope=function)
func TestErrorNamesTheFileAndTheLine(t *testing.T) {
	base, _ := Parse(good)
	for text, want := range map[string]string{"language: German\nenabled: 1\n": "line 2: expected true or false", "effort: high\n\nbatch: outside\n": "line 3: ", "ignore: [\n": "line ",
		"clean_code:\n  principles: []\n": "line 2: "} {
		for _, file := range Files {
			if _, err := base.ForRepository(file, text); err == nil || !strings.HasPrefix(err.Error(), file+", "+want) {
				t.Errorf("%q: %v", text, err)
			}
		}
	}
}

// @relation(REV-035, scope=function)
func TestGitHubServer(t *testing.T) {
	for given, want := range map[string]string{"": "https://github.com", ", url: https://git.example.com": "https://git.example.com", ", url: 'https://git.example.com:8443'": "https://git.example.com:8443",
		", url: http://git.example.com": "", ", url: https://git.example.com/x": "", ", url: https://u@git.example.com": ""} {
		if found, err := Parse(strings.Replace(good, "/k}", "/k"+given+"}", 1)); found.URL != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", given, found.URL, err)
		}
	}
}

// @relation(REV-060, REV-107, REV-134, scope=function)
func TestAdditionalRules(t *testing.T) {
	base, _ := Parse(good)
	own, err := Parse(good + "review: {rules: [kicad]}\n")
	if err != nil || !slices.Equal(own.Review.Rules, []string{"kicad"}) {
		t.Error(own.Review.Rules, err)
	}
	all := strings.Join(Packs, ", ")
	for file, want := range map[string][]string{"": {"openssf"}, "rules: []": {}, "rules: [" + all + "]": Packs, "rules: [vhdl, embedded]": {"vhdl", "embedded"}} {
		if found, err := base.ForRepository(Files[0], file); err != nil || !slices.Equal(found.Rules, want) {
			t.Errorf("%q: %v %v", file, found.Rules, err)
		}
	}
	for _, name := range Packs {
		if found, err := own.ForRepository(Files[0], "rules: ["+name+"]"); err != nil || !slices.Equal(found.Rules, []string{name}) {
			t.Error(name, found.Rules, err)
		}
	}
	if found, err := Parse(good + "review: {rules: []}\n"); err != nil || len(found.Review.Rules) != 0 {
		t.Error("the installation cannot switch off what is on by default", found.Review.Rules, err)
	}
}

// @relation(REV-133, REV-140, scope=function)
func TestChecksOfRequirementsAreOff(t *testing.T) {
	base, _ := Parse(good)
	if base.Review.CheckStatus || base.Review.CheckScope {
		t.Error("they are on without a setting")
	}
	found, err := base.ForRepository(Files[0], "requirements:\n  status: {enabled: true, agreed: [Ready]}\n  scope: {enabled: true, max_uids: 1, max_places: 2, long_function: 3, min_block: 4, min_share: 5}\n")
	if err != nil || !found.CheckStatus || !slices.Equal(found.StatusNames.Agreed, []string{"Ready"}) || !slices.Equal(found.StatusNames.Verified, []string{"Verified"}) ||
		!found.CheckScope || found.ScopeLimits != (ScopeLimits{1, 2, 3, 4, 5}) {
		t.Errorf("%+v %v", found, err)
	}
}

// @relation(REV-037, REV-113, scope=function)
func TestGroupsByDefault(t *testing.T) {
	base, _ := Parse(good)
	maintainers := []string{"maintainers"}
	if !slices.Equal(base.Authors, maintainers) || !slices.Equal(base.Commands, maintainers) || !slices.Equal(base.Deep, maintainers) || len(base.Allow) != 0 {
		t.Error("more people are authorised than maintainers", base.Authors, base.Commands, base.Deep, base.Allow)
	}
	if !slices.Equal(base.Review.Batch, []string{"outside"}) {
		t.Error("reviews for these people use the Batch API:", base.Review.Batch)
	}
	if found, err := base.ForRepository(Files[0], "batch: [maintainers, collaborators]"); err != nil || !slices.Equal(found.Batch, []string{"maintainers", "collaborators"}) {
		t.Error(found.Batch, err)
	}
}

// @relation(REV-101, scope=function)
func TestEveryPrincipleIsExplained(t *testing.T) {
	for _, file := range []string{"clean-code.md", "clean-code_de.md"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "docs", file))
		if err != nil {
			t.Fatal(err)
		}
		text, explained := string(data), []string{}
		for _, match := range regexp.MustCompile(`(?m)^## (.+)$`).FindAllStringSubmatch(text, -1) {
			explained = append(explained, match[1])
		}
		if !slices.Equal(slices.Sorted(slices.Values(explained)), slices.Sorted(slices.Values(Principles))) {
			t.Errorf("%s explains %v", file, explained)
		}
		for _, name := range Principles {
			if !strings.Contains(text, "| ["+name+"](#"+strings.ToLower(name)+") |") || !strings.Contains(text, "| "+RuleOf(name)+" |") {
				t.Errorf("%s: the table has no %s with its rule %s", file, name, RuleOf(name))
			}
		}
	}
	for _, one := range [][3]string{{"clean_code", "CC-RED-01", "DRY"}, {"clean_code", " CC-RED-01 Don't repeat yourself", "DRY"}, {"clean_code", "COR-01", ""}, {"clean_code", "", ""}, {"defect", "CC-RED-01", ""}} {
		if got := PrincipleOf(one[0], one[1]); got != one[2] {
			t.Errorf("%v: %q", one, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(good)
	f.Add("web: {address: 'http://a.lan', sign_in: {github: {client_id: Iv1, client_secret_file: /s, accounts: [1, Mole]}}}\n" + good)
	f.Fuzz(func(t *testing.T, text string) {
		found, err := Parse(text)
		if err != nil {
			return
		}
		if found.AppID < 1 || len(found.Repositories) == 0 || found.Limits.Month <= 0 {
			t.Errorf("%+v", found)
		}
		if (found.GitHubSignIn != nil || found.Password != nil) && found.OpenToEveryone {
			t.Error("a sign-in that nobody needs")
		}
	})
}

func FuzzForRepository(f *testing.F) {
	base, err := Parse(good)
	if err != nil {
		f.Fatal(err)
	}
	f.Add("rules: [kicad, {file: .clawdigger/rules/api.md, paths: ['api/**']}]\napprove: {enabled: true, not_files: [x]}\n")
	f.Fuzz(func(t *testing.T, text string) {
		found, err := base.ForRepository(Files[0], text)
		if err != nil {
			return
		}
		if found.Model != base.Review.Model {
			t.Error("a model that the installation does not allow:", found.Model)
		}
		for _, pattern := range Generated {
			if !strings.Contains(strings.Join(found.Ignore, " "), pattern) {
				t.Error("generated files are reviewed")
			}
		}
		for _, own := range found.OwnRules {
			if path := filepath.Clean(own.Path); !strings.HasPrefix(path, Folder+"/rules/") {
				t.Error("leads to another folder:", own.Path)
			}
		}
	})
}
