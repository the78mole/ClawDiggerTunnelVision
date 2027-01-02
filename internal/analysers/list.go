package analysers

import (
	_ "embed" // for the rules
	"path"
	"regexp"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// Analyser is a program that looks for mistakes in certain files.
type Analyser struct {
	Name string
	// Applies says whether the program reads such a file.
	Applies func(path string) bool
	// Pack is the name of the additional rules that a repository has to switch on for it.
	Pack string
	// List is the folder with the list that it compares with, see the package lists. Run leaves it out, see the package
	// vulnerabilities.
	List string

	command   []string // {config} is the folder with its settings, {list} the list. An empty program is one of our own
	parse     parser
	found     int      // the other exit code of a complete run besides 0
	oneByOne  bool     // it checks only the first file of a call
	needs     string   // another program that it starts
	everyLine bool     // it names every line of a place. Only the first changed one becomes a message
	anyOrder  bool     // its messages come in another order on every run
	settings  []string // files for {config}
}

// parser reads the output and the error output of a program.
type parser func(out, problem string, to *rows) error

// Rules of our own for ast-grep.
var (
	//go:embed rust.yml
	rustRules string
	//go:embed go.yml
	goRules string
)

// settings of the programs by the name of their file.
var settings = map[string]string{
	"rust.yml":    rustRules,
	"go.yml":      goRules,
	"oxlint.json": `{"categories": {"correctness": "warn", "suspicious": "warn"}}`,
	// A script in a page can be used by other scripts and by "onclick".
	"biome.json": `{
		"files": {"maxSize": 2000000},
		"css": {"parser": {"tailwindDirectives": true}},
		"linter": {"rules": {
			"recommended": false, "suspicious": {"recommended": true},
			"correctness": {"recommended": true, "noUnusedVariables": "off", "noUnusedFunctionParameters": "off", "noUnusedImports": "off"}
		}}
	}`,
}

func cppcheckWith(language string) []string {
	return []string{"cppcheck", "--enable=warning,portability", "--inconclusive", "--quiet", "--suppress=missingInclude",
		"--template={file}\t{line}\t{id}\t{message}", "--language=" + language}
}

func astGrepWith(rules string) []string {
	return []string{"ast-grep", "scan", "--no-ignore=hidden", "--no-ignore=dot", "--no-ignore=vcs", "--json=compact", "--rule={config}/" + rules}
}

// All analysers. A job names one by its place in this list, because the name is not unique: cppcheck stands there for C
// and for C++.
var All = []Analyser{
	{Name: "ruff", Applies: suffix(".py", ".pyi"), found: 1, parse: ruff, command: []string{"ruff", "check", "--isolated", "--no-cache",
		"--output-format=json", "--ignore-noqa", "--select=F,B,E9,PLE,PLW,S,ASYNC,DTZ,RUF006", "--ignore=S101"}},
	{Name: "shellcheck", Applies: suffix(".sh", ".bash"), found: 1, parse: shellcheck, command: []string{"shellcheck", "--norc", "--format=json1"}},
	{Name: "zizmor", Applies: isWorkflow, found: 1, parse: zizmor,
		command: []string{"zizmor", "--offline", "--no-config", "--no-ignores", "--no-exit-codes", "--format=json"}},
	{Name: "actionlint", Applies: isWorkflow, found: 1, parse: actionlint, command: []string{"actionlint", "-pyflakes=", "-format", "{{json .}}"}},
	{Name: "ghdl", Applies: suffix(".vhd", ".vhdl"), Pack: "vhdl", needs: "ghdl", parse: own("", "text"), command: []string{"", "vhdl"}},
	{Name: "hadolint", Applies: isDockerfile, found: 1, parse: plain("file", "line", "code", "message"),
		command: []string{"hadolint", "--no-fail", "--disable-ignore-pragma", "--format=json"}},
	{Name: "oxlint", Applies: suffix(".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte", ".astro"), found: 1, anyOrder: true,
		parse: oxlint, command: []string{"oxlint", "-c", "{config}/oxlint.json", "--format=json"}, settings: []string{"oxlint.json"}},
	{Name: "cppcheck", Applies: suffix(".c"), parse: cppcheck, command: cppcheckWith("c")},
	// Headers are read as C++, because C++ in a header read as C is a syntax error.
	{Name: "cppcheck", Applies: suffix(".cc", ".cpp", ".cxx", ".h", ".hpp"), parse: cppcheck, command: cppcheckWith("c++")},
	// The program of an Arduino sketch is C++ without the lines that the build adds.
	{Name: "cppcheck", Applies: suffix(".ino"), Pack: "arduino", parse: cppcheck, command: cppcheckWith("c++")},
	// @relation(REV-077, scope=line)
	// Clippy would have to compile the dependencies, which executes their code.
	{Name: "ast-grep", Applies: suffix(".rs"), everyLine: true, parse: astGrep, command: astGrepWith("rust.yml"), settings: []string{"rust.yml"}},
	// Also checks the scripts and styles inside HTML.
	{Name: "biome", Applies: suffix(".html", ".htm", ".css"), found: 1, parse: biome,
		command: []string{"biome", "lint", "--config-path={config}", "--reporter=json", "--max-diagnostics=none"}, settings: []string{"biome.json"}},
	{Name: "syntax", Applies: isData, parse: own("", "text"), command: []string{"", "syntax"}},
	// "-n" reads the script without running it, "-f" leaves out the start files.
	{Name: "zsh", Applies: isZsh, found: 1, oneByOne: true, parse: zsh, command: []string{"zsh", "-f", "-n"}},
	{Name: "emulation", Applies: isWorkflow, parse: own("rule", "text"), command: []string{"", "emulation"}},
	{Name: "RustSec", Applies: func(file string) bool { return path.Base(file) == "Cargo.lock" }, List: "rustsec", parse: own("id", ""),
		command: []string{"", "rustsec", "{list}"}},
	// go vet, staticcheck and gosec need the types of all packages. To load them, go can run other programs (cgo).
	// @relation(REV-901, scope=line)
	{Name: "ast-grep", Applies: suffix(".go"), everyLine: true, parse: astGrep, command: astGrepWith("go.yml"), settings: []string{"go.yml"}},
}

// WithList says whether an analyser of this name compares with a list. Everybody can read these lists.
func WithList(name string) bool {
	for _, one := range All {
		if one.Name == name && one.List != "" {
			return true
		}
	}
	return false
}

// ending of a file name in small letters, with its point. Points at the start of the name do not count.
func ending(file string) string {
	name := strings.TrimLeft(path.Base(file), ".")
	if at := strings.LastIndexByte(name, '.'); at >= 0 {
		return characters.Lower(name[at:])
	}
	return ""
}

func suffix(endings ...string) func(string) bool {
	known := map[string]bool{}
	for _, one := range endings {
		known[one] = true
	}
	return func(file string) bool { return known[ending(file)] }
}

func isWorkflow(file string) bool {
	return strings.HasPrefix(file, ".github/workflows/") && (strings.HasSuffix(file, ".yml") || strings.HasSuffix(file, ".yaml"))
}

func isDockerfile(file string) bool {
	name := characters.Lower(path.Base(file))
	return name == "dockerfile" || strings.HasPrefix(name, "dockerfile.") || strings.HasSuffix(name, ".dockerfile")
}

func isZsh(file string) bool {
	switch file[strings.LastIndexByte(file, '/')+1:] {
	case ".zshrc", ".zshenv", ".zprofile", ".zlogin", ".zlogout":
		return true
	}
	return strings.HasSuffix(file, ".zsh")
}

func isData(file string) bool {
	return dataFiles[ending(file)] != nil && !isWorkflow(file) // actionlint reports syntax errors in workflows
}

var shebang = regexp.MustCompile(`^#![^\n]*?\b(zsh|bash|dash|ksh|sh)\b`)

// readAs gives the path, with the ending that fits the first line of a shell script.
func readAs(s *snapshot.Snapshot, file string) (string, error) {
	switch ending(file) {
	case "", ".sh", ".bash":
	default:
		return file, nil
	}
	start, err := s.Beginning(file, 200)
	if err != nil {
		return "", err
	}
	if match := shebang.FindSubmatch(start); match == nil {
		return file, nil
	} else if string(match[1]) == "zsh" {
		return file + ".zsh", nil
	}
	return file + ".sh", nil
}
