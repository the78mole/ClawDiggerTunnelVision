package analysers

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// Finds jobs in GitHub workflows that build or test for arm64 on an x86 runner through emulation. GitHub offers runners with
// arm64, on which the same work takes a fraction of the time. Only what the file says for sure is reported: a runner of
// unknown kind, a call of another workflow and compiling for arm64 without emulation give no message.
//
// @relation(REV-070, scope=file)

const (
	emulationRule = "emulated-arm64"
	emulationText = "%s with emulation on an x86 runner, which takes several times as long as on a native one. GitHub has " +
		"runners with arm64 for Linux (such as ubuntu-24.04-arm), free of charge in public repositories. Severity low. " +
		"No finding if the Dockerfile compiles on $BUILDPLATFORM and starts nothing for arm64."
)

// The expressions for words have to work for all scripts, and \b only knows ASCII. So they name what stands around the word.
var (
	// The runners of GitHub with Linux on x86. Everything else can be a runner of the user, and only Linux emulates here.
	x86Runner = regexp.MustCompile(`^ubuntu-(?:latest|slim|\p{Nd}[\p{L}\p{N}_.]*)$`)
	condition = regexp.MustCompile(`^(?:matrix\.([\p{L}\p{N}_.-]+)|(runner\.(?:arch|os)))` + space + `*([!=]=)` + space + `*'([^']*)'$`)
	decides   = regexp.MustCompile(`(?:^|` + notWord + `)(?:matrix|runner)\.`)
	arm       = regexp.MustCompile(`(?:^|` + notWord + `)(?:arm64|aarch64)(?:$|` + notWord + `)`)
	wheelArch = regexp.MustCompile(`(?:^|` + notWord + `)(?:aarch64|all)(?:$|` + notWord + `)`)
	fromList  = regexp.MustCompile(`\$\{\{` + space + `*matrix\.([\p{L}\p{N}_.-]+)` + space + `*\}\}`)
	variable  = regexp.MustCompile(`\$\{\{` + space + `*env\.(` + word + `+)` + space + `*\}\}|\$\{(` + word + `+)\}|\$(` + word + `+)`)
	comment   = regexp.MustCompile(`(?m)^[ \t]*#.*$`)
	qemu      = regexp.MustCompile(`tonistiigi/binfmt|multiarch/qemu-user-static|(?:^|` + notWord + `)qemu-user(?:-static|-binfmt)?(?:$|` + notWord + `)`)
	option    = regexp.MustCompile(`--(?:platform|target)(?:$|` + notWord + `)`)
	docker    = regexp.MustCompile(`(--platform[= ]` + space + `*["']?[\p{L}\p{N}_/,]*linux/(?:arm64|aarch64))(?:$|` + notWord + `)`)
	// "cross build" only compiles. The other commands start the program, which needs QEMU.
	cross = regexp.MustCompile(`(?:^|` + notWord + `)(cross` + space + `+(?:\+` + noSpace + `+` + space + `+)?(?:test|run|bench)` +
		`(?:(?:[^\\\n;&|\p{L}\p{N}_]|\\.|\\\n)(?:[^\\\n;&|]|\\.|\\\n)*?)??` +
		`--target[= ]` + space + `*["']?aarch64-` + noSpace + `*linux)`)
)

func checkEmulation(file string, data []byte, to io.Writer) error {
	for _, one := range emulated(data) {
		_, err := fmt.Fprintf(to, "{\"file\": %s, \"line\": %d, \"rule\": %s, \"text\": %s}\n", quote(file), one.line, quote(emulationRule),
			quote(fmt.Sprintf(emulationText, one.text)))
		if err != nil {
			return err
		}
	}
	return nil
}

// emulated gives every place, with what runs there.
func emulated(data []byte) []mistake {
	readable := sameVersion(data)
	root := onlyDocument(readable)
	if root == nil {
		root = onlyDocument(withoutQuestions(readable))
	}
	if root == nil {
		return nil // actionlint reports it
	}
	w := &workflow{root: root, source: strings.Split(snapshot.Decode(data), "\n"), found: map[mistake]bool{},
		work: work{left: maxWork}}
	for _, job := range pairs(child(w.root, "jobs")) {
		if w.deep = false; w.left >= 0 {
			w.job(job.value)
		}
	}
	found := make([]mistake, 0, len(w.found))
	for one := range w.found {
		found = append(found, one)
	}
	slices.SortFunc(found, func(a, b mistake) int { return cmp.Or(cmp.Compare(a.line, b.line), strings.Compare(a.text, b.text)) })
	return found
}

func onlyDocument(data []byte) *yaml.Node {
	reader := yaml.NewDecoder(bytes.NewReader(data))
	var first, second yaml.Node
	if reader.Decode(&first) != nil || !errors.Is(reader.Decode(&second), io.EOF) || len(first.Content) != 1 {
		return nil
	}
	return first.Content[0]
}

type workflow struct {
	work
	root   *yaml.Node
	source []string // lines of the file
	found  map[mistake]bool
}

func (w *workflow) job(job *yaml.Node) {
	rows := rowsOf(child(job, "strategy", "matrix"), &w.work)
	found := map[mistake]bool{}
	for _, values := range rows {
		one := &run{workflow: w, job: job, row: values}
		for _, place := range one.places() {
			found[place] = true
		}
		if w.over() {
			return
		}
	}
	for place := range found {
		w.found[place] = true
	}
}

// run is a job with the values of one row of its matrix.
type run struct {
	*workflow
	job *yaml.Node
	row row
	env map[string]string // of the workflow and the job
}

// step that runs, with its commands.
type step struct {
	node     *yaml.Node
	commands *yaml.Node
	script   string // the commands without comments, with the variables filled in
}

func (r *run) places() []mistake {
	if !r.onX86() {
		return nil
	}
	r.env = r.variables(r.root, r.job)
	var steps []step
	emulates := false
	for _, node := range items(child(r.job, "steps")) {
		if r.left -= stepWork; !r.counts(node) {
			continue
		}
		one := step{node: node, commands: child(node, "run")}
		if one.commands != nil {
			one.script = r.text(one.commands)
			if strings.Contains(one.script, "#") {
				one.script = comment.ReplaceAllString(one.script, "")
			}
			one.script = r.filled(one.script, node)
		}
		steps = append(steps, one)
		emulates = emulates || r.bringsQEMU(one)
		if r.over() {
			return nil
		}
	}
	var found []mistake
	for _, one := range steps {
		found = append(found, r.inStep(one, emulates)...)
	}
	return found
}

func (r *run) onX86() bool {
	runner := child(r.job, "runs-on")
	return (runner == nil || runner.Kind != yaml.MappingNode) && // a group of runners
		x86Runner.MatchString(characters.Strip(r.text(runner)))
}

// text with the values of the matrix filled in.
func (r *run) text(node *yaml.Node) string {
	text := textIn(node)
	if r.left -= len(text); !strings.Contains(text, "${{") {
		return text // like all such questions here, this is much faster than an expression
	}
	return replace(fromList, text, &r.work, func(groups []string) (string, bool) {
		value, known := r.row[groups[1]]
		return value, known
	})
}

// variables that these parts of the workflow set. The last one wins.
func (r *run) variables(places ...*yaml.Node) map[string]string {
	env := map[string]string{}
	for _, place := range places {
		for _, one := range pairs(child(place, "env")) {
			env[one.name] = r.text(one.value)
		}
	}
	return env
}

// filled puts the variables that the workflow sets into a text.
func (r *run) filled(text string, node *yaml.Node) string {
	if !strings.Contains(text, "$") {
		return text
	}
	own := r.variables(node)
	return replace(variable, text, &r.work, func(groups []string) (string, bool) {
		name := groups[1] + groups[2] + groups[3]
		if value, known := own[name]; known {
			return value, true
		}
		value, known := r.env[name]
		return value, known
	})
}

// counts says whether a step runs in this job. If the matrix decides in a way that is not understood here, it does not count.
func (r *run) counts(node *yaml.Node) bool {
	text := strings.TrimSuffix(strings.TrimPrefix(characters.Strip(textIn(child(node, "if"))), "${{"), "}}")
	if text = characters.Strip(text); text == "false" {
		return false
	}
	r.left -= len(text)
	for part := range strings.SplitSeq(text, "&&") {
		if match := condition.FindStringSubmatch(characters.Strip(part)); match != nil {
			value := map[string]string{"runner.arch": "x64", "runner.os": "linux"}[match[2]]
			if value == "" {
				value = r.row[match[1]]
			}
			if (characters.Lower(value) == characters.Lower(match[4])) != (match[3] == "==") {
				return false
			}
		} else if decides.MatchString(part) {
			return false
		}
	}
	return true
}

func uses(node *yaml.Node, action string) bool {
	rest, ok := strings.CutPrefix(characters.Lower(textIn(child(node, "uses"))), action)
	return ok && (strings.HasPrefix(rest, "@") || strings.HasPrefix(rest, "/"))
}

func (r *run) bringsQEMU(one step) bool {
	if uses(one.node, "docker/setup-qemu-action") {
		platforms := r.filled(r.text(child(one.node, "with", "platforms")), one.node)
		return platforms == "" || strings.Contains(platforms, "all") || arm.MatchString(platforms)
	}
	return (strings.Contains(one.script, "qemu") || strings.Contains(one.script, "binfmt")) && qemu.MatchString(one.script)
}

// wheels is where cibuildwheel gets arm64 as an architecture. It tests every wheel, in a container of this architecture.
func (r *run) wheels(one step) *yaml.Node {
	if !uses(one.node, "pypa/cibuildwheel") && !strings.Contains(one.script, "cibuildwheel") {
		return nil
	}
	for _, name := range []string{"CIBW_ARCHS_LINUX", "CIBW_ARCHS"} { // the special one and the nearest one win
		for _, place := range []*yaml.Node{one.node, r.job, r.root} {
			if node := child(place, "env", name); node != nil {
				if wheelArch.MatchString(r.text(node)) {
					return node
				}
				return nil
			}
		}
	}
	return nil
}

// inStep gives line and what runs there.
func (r *run) inStep(one step, emulates bool) []mistake {
	var found []mistake
	forARM := func(action, input string) *yaml.Node {
		if node := child(one.node, "with", input); node != nil && uses(one.node, action) && arm.MatchString(r.filled(r.text(node), one.node)) {
			return node
		}
		return nil
	}
	if emulates {
		if node := forARM("docker/build-push-action", "platforms"); node != nil {
			found = append(found, mistake{node.Line, "this image for arm64 is built"})
		}
	}
	if node := forARM("uraimo/run-on-arch-action", "arch"); node != nil {
		found = append(found, mistake{node.Line, "these commands for arm64 run"})
	}
	if node := r.wheels(one); node != nil {
		found = append(found, mistake{node.Line, "these wheels for arm64 are built and tested"})
	}
	if emulates {
		found = append(found, r.inScript(one, docker, "this container for arm64 is built or runs")...)
	}
	return append(found, r.inScript(one, cross, "this program for arm64 runs")...)
}

// inScript gives the line of every match. The first group of the expression is the match without what stands around it.
func (r *run) inScript(one step, command *regexp.Regexp, text string) []mistake {
	if !strings.Contains(one.script, "linux") {
		return nil
	}
	var found []mistake
	lines, counted := 0, 0
	for from := 0; ; {
		match := command.FindStringSubmatchIndex(one.script[from:])
		if match == nil {
			return found
		}
		start := from + match[2]
		lines += strings.Count(one.script[counted:start], "\n")
		counted = start
		line := one.commands.Line
		switch style := one.commands.Style; {
		case one.commands.Kind != yaml.ScalarNode:
		case style&yaml.LiteralStyle != 0:
			line += 1 + lines
		case style&yaml.FoldedStyle != 0:
			line = r.optionIn(line)
		}
		if last := (mistake{line, text}); len(found) == 0 || found[len(found)-1] != last {
			found = append(found, last)
		}
		_, size := utf8.DecodeLastRuneInString(one.script[:from+match[3]])
		from += match[3] - size // the expression has to see that the next word does not begin here
	}
}

// optionIn finds the line in a block whose lines are joined: the option has to show the place.
func (r *run) optionIn(first int) int {
	if first > len(r.source) { // YAML knows more line breaks than this file has lines
		return first
	}
	indent := -1 // of the block
	if header := blockHeader.FindStringSubmatch(r.source[first-1]); header != nil {
		more, _ := strconv.Atoi(header[2])
		indent = len(header[1]) + more
	}
	for number := first; number < len(r.source); number++ {
		line := r.source[number]
		if option.MatchString(line) {
			return number + 1
		}
		text := strings.TrimLeft(line, " ")
		if strings.TrimRight(text, "\r") == "" {
			continue
		}
		if own := len(line) - len(text); indent < 0 {
			indent = own
		} else if own < indent {
			break // behind the block
		}
	}
	return first
}

// blockHeader of a block that says how far its lines are moved to the right, compared with the name before it.
var blockHeader = regexp.MustCompile(`^([ -]*)[^ -].*[ \t]>[-+]?([1-9])[-+]?[ \t\r]*(?:#.*)?$`)
