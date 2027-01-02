package review

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/recipe"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	translated "github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

var (
	ruleLine  = regexp.MustCompile(`(?m)^- \*\*([A-Z]+(?:-[A-Z]+)?-\d\d)\b.*$`)
	sourceKey = regexp.MustCompile(`\[([A-Z][A-Z0-9-]*)\](\(?)`) // with a bracket after it, it is a link
)

// idsIn are the IDs of the rules in a text, in their order.
func idsIn(text string) []string {
	found := []string{}
	for _, match := range ruleLine.FindAllStringSubmatch(text, -1) {
		found = append(found, match[1])
	}
	return found
}

func sourcesIn(text string) []string {
	found := []string{}
	for _, match := range sourceKey.FindAllStringSubmatch(text, -1) {
		if match[2] == "" {
			found = append(found, match[1])
		}
	}
	return found
}

// @relation(REV-060, scope=function)
func TestRulesAndTheirSources(t *testing.T) {
	names := []string{"search", "sequence", "verify", "severity", "clean-code", "requirements", "status", "scope"}
	entries, err := texts.ReadDir("rules/packs")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, entry := range entries {
		files = append(files, strings.TrimSuffix(entry.Name(), ".md"))
	}
	if want := slices.Sorted(slices.Values(config.Packs)); !slices.Equal(files, want) {
		t.Errorf("the files of the additional rules are %v instead of %v", files, want)
	}
	for _, name := range config.Packs {
		names = append(names, "packs/"+name)
	}
	count, used := map[string]int{}, map[string][]string{}
	for _, name := range names {
		text := rules(name)
		for _, id := range idsIn(text) {
			count[id]++
		}
		for _, line := range ruleLine.FindAllString(text, -1) {
			if len(sourcesIn(line)) == 0 {
				t.Errorf("%s: no source for %.60s", name, line)
			}
		}
		for _, key := range sourcesIn(text) {
			if file := name + ".md"; !slices.Contains(used[key], file) {
				used[key] = append(used[key], file)
			}
		}
	}
	if len(count) <= 100 {
		t.Error("only", len(count), "rules")
	}
	for id, times := range count {
		if times != 1 {
			t.Error(id, "stands there", times, "times")
		}
	}
	listed := map[string][]string{}
	for line := range strings.Lines(file("rules/SOURCES.md")) {
		cells := strings.Split(strings.TrimSpace(line), " | ")
		if key, isRow := strings.CutPrefix(cells[0], "| "); isRow && len(cells) > 1 {
			listed[key] = slices.Sorted(slices.Values(strings.Split(strings.TrimRight(cells[len(cells)-1], " |"), ", ")))
		}
	}
	maps.DeleteFunc(listed, func(key string, _ []string) bool { return !regexp.MustCompile(`^[A-Z][A-Z0-9-]*$`).MatchString(key) }) // the head of the table
	for key := range used {
		slices.Sort(used[key])
	}
	if !maps.EqualFunc(used, listed, slices.Equal) {
		t.Errorf("used are\n%v\nlisted are\n%v", used, listed)
	}
}

// pull request that only adds these files.
func pull(t *testing.T, paths ...string) *snapshot.Snapshot {
	t.Helper()
	added := recipe.Commit{Parents: []int{0}}
	for _, path := range paths {
		added.Files = append(added.Files, recipe.File{Path: path, Data: text("a = 1\n")})
	}
	folder, names := recipe.Build(t, []recipe.Commit{{Files: []recipe.File{{Path: "x", Data: text("x\n")}}}, added})
	s, err := snapshot.Open(t.Context(), folder, names[0], names[1], snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// reviewed with the given answers of the model. system are the rules that it got.
func reviewed(t *testing.T, s *snapshot.Snapshot, settings config.Review, answers ...string) (result *Result, system string, asked []string) {
	t.Helper()
	change, err := Readable(s, &settings)
	if err != nil {
		t.Fatal(err)
	}
	result, err = Order{Snapshot: s, Change: change, Settings: settings, Model: scripted(&asked, answers...), Marker: "m", LookAgain: true, Texts: translated.New("English", nil),
		Analyse:  func(context.Context, *snapshot.Snapshot) ([]report.Report, error) { return nil, nil },
		Progress: func(Progress) error { return nil }}.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i, one := range asked {
		var request struct{ System []struct{ Text string } }
		if err := json.Unmarshal([]byte(one), &request); err != nil || len(request.System) != 1 || i > 0 && request.System[0].Text != system {
			t.Fatal("not every pass has the same rules", err)
		}
		system = request.System[0].Text
	}
	return result, system, asked
}

// settingsWith the entries of a settings file in the repository.
func settingsWith(t *testing.T, file string) config.Review {
	t.Helper()
	service, err := config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\n")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := service.ForRepository(config.Files[0], file)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

const noFindings = `{"findings":[]}`

// Each of the additional rules has a switch of its own, and without it the model never gets them.
//
// @relation(REV-060, REV-107, scope=function)
func TestAdditionalRulesHaveToBeSwitchedOn(t *testing.T) {
	everything := pull(t, "a.kicad_sch", "b.vhd", "c.c", "d.ino", "e.sdoc", "f.yml")
	given := func(s *snapshot.Snapshot, file string) []string {
		t.Helper()
		_, system, _ := reviewed(t, s, settingsWith(t, file), inText(noFindings), inText(noFindings), inText(noFindings))
		return idsIn(system)
	}
	of := func(names ...string) []string { return idsIn(rules(names...)) }
	without := given(everything, "rules: []")
	for _, name := range config.Packs {
		want := slices.Clone(without)
		if slices.Contains(forRequirements, name) { // they share some rules
			want = append(want, of("requirements")...)
		}
		want = append(want, of("packs/"+name)...)
		if got := given(everything, "rules: ["+name+"]"); len(of("packs/"+name)) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s: the model gets %v instead of %v", name, got, want)
		}
	}
	if got, want := given(everything, ""), append(slices.Clone(without), of("packs/openssf")...); !slices.Equal(got, want) { // see REV-134
		t.Errorf("without a setting, the model gets %v instead of %v", got, want)
	}
	all := "rules: [" + strings.Join(config.Packs, ", ") + "]"
	if got := given(everything, all); !slices.Equal(got, append(append(slices.Clone(without), of("requirements")...), of(prefixed(config.Packs)...)...)) {
		t.Errorf("all of them together are %v", got)
	}
	if got, want := given(pull(t, "c.c"), all), append(slices.Clone(without), of("packs/embedded", "packs/freertos", "packs/arduino", "packs/automotive")...); !slices.Equal(got, want) {
		t.Errorf("rules that fit no changed file: %v instead of %v", got, want)
	}
}

func prefixed(names []string) (found []string) {
	for _, name := range names {
		found = append(found, "packs/"+name)
	}
	return found
}

// @relation(REV-029, REV-101, scope=function)
func TestCleanCode(t *testing.T) {
	s := pull(t, "b.py")
	remark := func(rule string) string {
		return fmt.Sprintf(`{"kind":"clean_code","rule":%q,"severity":"critical","path":"b.py","line":1,"title":%q,"text":"Text"}`, rule, rule)
	}
	wrong := `{"kind":"defect","rule":"","severity":"high","path":"b.py","line":1,"title":"no remark","text":"Text"}`
	found := func(all ...string) string { return inText(`{"findings":[` + strings.Join(all, ",") + `]}`) }
	keep := func(count int) string {
		var all []string
		for number := range count {
			all = append(all, fmt.Sprintf(`{"number":%d,"decision":"correct","reason":"","severity":"high","path":"b.py","line":1,"title":"%d","text":"x"}`, number+1, number+1))
		}
		return inText(`{"decisions":[` + strings.Join(all, ",") + `]}`)
	}
	cleanRules := func(system string) []string {
		return slices.DeleteFunc(idsIn(system), func(id string) bool { return !strings.HasPrefix(id, "CC-") })
	}
	every := []string{}
	for _, name := range config.Principles {
		every = append(every, config.RuleOf(name))
	}
	for _, one := range []struct {
		name, file string
		given      []string // remarks of the model
		rules      []string
		kept       int
		dropped    int
	}{
		{"by default", "", []string{remark("CC-RED-01"), remark("CC-BLU-02"), wrong}, every, 2, 0},
		{"never too many", "", slices.Repeat([]string{remark("CC-RED-01")}, 7), every, 5, 2},
		{"some principles", "clean_code: {principles: [KISS, YAGNI]}", []string{remark("CC-RED-01"), remark("CC-RED-02")}, []string{"CC-RED-02", "CC-BLU-02"}, 1, 0},
		{"switched off", "clean_code: {enabled: false}", nil, nil, 0, 0},
	} {
		none := found()
		answers := []string{none, none}
		if one.rules != nil {
			answers = append(answers, found(one.given...), keep(one.kept+one.dropped))
		}
		result, system, asked := reviewed(t, s, settingsWith(t, one.file), answers...)
		if got := cleanRules(system); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(one.rules))) {
			t.Errorf("%s: the rules are %v instead of %v", one.name, got, one.rules)
		}
		if len(asked) != len(answers) || len(result.Findings) != one.kept || len(result.Dropped) != one.dropped || result.Verdict() != "clear" {
			t.Errorf("%s: %d requests, %+v, %s", one.name, len(asked), result, result.Verdict())
		}
		for _, remark := range result.Findings {
			if remark.Severity != "none" {
				t.Errorf("%s: %+v could block a merge", one.name, remark)
			}
			if name := config.PrincipleOf(cleanCode, remark.Rule); name == "" || !strings.Contains(result.Markdown(), "### "+name+": "+remark.Title+"\n") {
				t.Errorf("%s: %q does not name its principle", one.name, remark.Title)
			}
		}
	}
}
