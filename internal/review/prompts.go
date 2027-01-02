package review

import (
	"bytes"
	"embed"
	"encoding/json"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// All passes share one system prompt and one schema. A change of either would throw away the cache, and the whole material
// would be paid for again.

//go:embed prompts rules
var texts embed.FS

func file(name string) string {
	data, err := texts.ReadFile(name)
	if err != nil {
		panic("the texts are part of the program: " + err.Error())
	}
	return string(data)
}

// prompt with its gaps filled: a name and a value, and so on. The values are never read as prompts with gaps.
func prompt(name string, values ...string) string {
	for i := 0; i < len(values); i += 2 {
		values[i] = "{" + values[i] + "}"
	}
	return strings.NewReplacer(values...).Replace(file("prompts/" + name + ".txt"))
}

// rules are some of the files with review rules as one text.
//
// @relation(REV-028, scope=function)
func rules(names ...string) string {
	found := make([]string, len(names))
	for i, name := range names {
		found[i] = file("rules/" + name + ".md")
	}
	return strings.Join(found, "\n\n")
}

func schema(name string) json.RawMessage {
	var out bytes.Buffer
	if err := json.Compact(&out, []byte(file("prompts/"+name+".json"))); err != nil {
		panic("the schemas are part of the program: " + err.Error())
	}
	return out.Bytes()
}

var answerSchema, guideSchema = schema("schema"), schema("guide-schema")

// leftOut are the rules of the principles that are not selected.
func leftOut(principles []string) []string {
	var found []string
	for _, name := range config.Principles {
		if !slices.Contains(principles, name) {
			found = append(found, config.RuleOf(name))
		}
	}
	return found
}

// cleanCodeRules are the clean code rules without the principles that are not selected.
//
// @relation(REV-029, scope=function)
func cleanCodeRules(principles []string) string {
	text, without := rules("clean-code"), leftOut(principles)
	if len(without) == 0 {
		return text
	}
	lines := slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool {
		return slices.ContainsFunc(without, func(rule string) bool { return strings.HasPrefix(line, "- **"+rule+" ") })
	})
	chosen := make([]string, len(principles))
	for i, name := range principles {
		chosen[i] = config.RuleOf(name)
	}
	return strings.Join(lines, "\n") + "\nOnly these rules apply here: " + strings.Join(chosen, ", ") + ". Make no remark about any other principle.\n"
}

// documents are files in which people keep requirements: StrictDoc, ReqIF, Doorstop, Sphinx-Needs and plain ones.
var documents = []string{".sdoc", ".reqif", ".md", ".markdown", ".rst", ".adoc", ".asciidoc", ".txt", ".tex", ".yml", ".yaml"}

// Packs for written requirements share the file requirements.md.
var forRequirements = []string{"ears", "sophist", "incose", "iso29148"}

// packFiles are the endings of the files without which additional rules do not matter. The others go with every change.
var packFiles = map[string][]string{
	"kicad": {".kicad_sch", ".kicad_pcb", ".kicad_sym", ".kicad_mod", ".kicad_pro", ".kicad_dru"},
	"vhdl":  {".vhd", ".vhdl", ".xdc", ".sdc", ".lpf", ".pcf", ".ucf"},
	"ears":  documents, "sophist": documents, "incose": documents, "iso29148": documents,
	"openssf": {".yml", ".yaml", ".json", ".json5", ".toml", ".md", ".txt", ""}, // "" stands for LICENSE and Dockerfile
}

// ending of the name of a file. Points at its beginning do not count.
func ending(path string) string {
	name := strings.TrimLeft(path[strings.LastIndexByte(path, '/')+1:], ".")
	if at := strings.LastIndexByte(name, '.'); at >= 0 {
		return characters.Lower(name[at:])
	}
	return ""
}

// packs are the additional rules that are switched on and fit a changed file.
//
// @relation(REV-060, REV-107, scope=function)
func packs(chosen []string, s *snapshot.Snapshot) ([]string, error) {
	touched, err := s.TouchedFiles()
	if err != nil {
		return nil, err
	}
	var found []string
	shared := false
	for _, name := range config.Packs {
		only := packFiles[name]
		if !slices.Contains(chosen, name) ||
			only != nil && !slices.ContainsFunc(touched, func(path string) bool { return slices.Contains(only, ending(path)) }) {
			continue
		}
		found = append(found, rules("packs/"+name))
		shared = shared || slices.Contains(forRequirements, name)
	}
	if shared {
		found = slices.Insert(found, 0, rules("requirements"))
	}
	if len(found) > 0 {
		found = slices.Insert(found, 0, prompt("packs"))
	}
	return found, nil
}

// ownRules are the rules of the repository itself that fit a changed file.
//
// @relation(REV-105, scope=function)
func ownRules(all []config.OwnRules, s *snapshot.Snapshot) ([]string, error) {
	// After a push, the whole pull request still counts. What is new can break a rule about the files before it.
	change := s.WithoutSince()
	var found []string
	for _, one := range all {
		if len(one.Only) > 0 {
			if fits, err := change.Touches(one.Only); err != nil {
				return nil, err
			} else if !fits {
				continue
			}
		}
		found = append(found, "File `"+one.Path+"`:\n\n"+one.Text)
	}
	if len(found) > 0 {
		found = slices.Insert(found, 0, prompt("own-rules"))
	}
	return found, nil
}

// cleanDescription leaves out the section that Sourcery adds to the description: from its heading to the next one that is not
// below it.
func cleanDescription(text string) string {
	var out strings.Builder
	level := 0 // of the heading of the section that is left out
	for line := range strings.SplitAfterSeq(text, "\n") {
		marks := len(line) - len(strings.TrimLeft(line, "#"))
		if heading := marks >= 1 && marks <= 6 && strings.HasPrefix(line[marks:], " "); heading && (level == 0 || marks <= level) {
			level = 0
			if rest, ok := strings.CutPrefix(line[marks:], " Summary by Sourcery"); ok && !startsWithWord(rest) {
				level = marks
			}
		}
		if level == 0 {
			out.WriteString(line)
		}
	}
	return characters.Strip(out.String())
}

func startsWithWord(text string) bool {
	for _, first := range text {
		return characters.IsWord(first)
	}
	return false
}
