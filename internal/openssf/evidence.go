package openssf

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// programStart is how many bytes tell whether a file is a program.
const programStart = 64_000

// anyCase compiles an expression for which upper and lower case are the same, also for the letter i of other languages.
func anyCase(expression string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)` + strings.NewReplacer(`(?i:`, `(?i:`, `\.`, `\.`, `i`, characters.I).Replace(expression))
}

const (
	before       = characters.Before
	after        = characters.After
	documentType = `(?:\.(?:md|markdown|rst|adoc|txt))?\z`
)

var (
	policy       = anyCase(`\A(?:\.github/|docs/|\.well-known/)?security` + documentType)
	contributing = anyCase(`\A(?:\.github/|docs/)?contributing` + documentType)
	licenseWords = []string{"license", "licence", "unlicense", "copying", "copyright"}
	otherWords   = []string{"third", "thirdparty", "3rd", "header"} // the license of something else
	code         = []string{".py", ".go", ".js", ".ts", ".json", ".yml", ".yaml", ".rs", ".java", ".c", ".h", ".sh", ".tmpl", ".lock"}
	updates      = regexp.MustCompile(`\A(?:\.github/dependabot\.ya?ml|(?:\.github/|\.gitlab/)?renovate\.json5?|\.renovaterc(?:\.json5?)?|` +
		`(?:\.github/|\.config/)?\.?scala-steward\.conf)\z`)

	workflow = regexp.MustCompile(`\A\.github/(?:workflows/[^/]+|actions/.+/action|actions/action)\.ya?ml\z`)
	// Settings of other services that run checks or releases. They are only searched as text.
	otherCI = regexp.MustCompile(`\A(?:\.gitlab-ci\.yml|azure-pipelines\.ya?ml|\.circleci/config\.yml|Jenkinsfile|\.travis\.yml|\.?goreleaser\.ya?ml` +
		`|\.pre-commit-config\.yaml)\z`)

	// "upload-sarif" alone only shows results, for example those of Scorecard.
	sast = anyCase(`github/codeql-action/(?:init|analyze)@|` + before + `(?:codeql database` + after + `|sonar(?:source|cloud|qube|-scanner)|(?:semgrep|bandit` +
		`|gosec|brakeman|flawfinder|checkmarx|veracode|fortify|snyk code|devskim|coverity|sast)` + after + `)` +
		`|/codeql[` + characters.WordClass + `.-]*\.ya?ml`)
	signing = anyCase(before + `cosign (?:sign|attest)|sigstore/gh-action-sigstore-python|actions/attest` + after + `|slsa-github-generator` +
		`|(?m:^)(?:docker_|binary_)?signs:`)
	// A program and the option with which it signs, in the same line.
	signers = [][2]*regexp.Regexp{
		{anyCase(`gpg2?`), anyCase(`--detach-sig|--clear-?sign|--sign` + after + `|-[a-z\x{130}\x{131}]*b` + after)},
		{anyCase(`minisign`), anyCase(` -S`)},
	}
	attested    = anyCase(`--(?:provenance|attestations)`)
	switchedOff = anyCase(`\A[= ]+["']?(?:false|0)` + after)
	published   = anyCase(`pypa/gh-action-pypi-publish`)
	unattested  = anyCase(` without attestations`)
	release     = anyCase(before + `(?:gh release (?:create|upload)` + after + `|(?:npm|cargo|uv|poetry|pnpm) publish` + after + `|twine upload` + after + `)` +
		`|action-gh-release|ncipollo/release-action|goreleaser|actions/create-release|pypa/gh-action-pypi-publish|semantic-release`)
	wrapper = regexp.MustCompile(`gradle/(?:actions/(?:wrapper-validation|setup-gradle)|wrapper-validation-action)@`)
)

// isSigned says whether these commands sign something.
func isSigned(text string) bool {
	if signing.MatchString(text) {
		return true
	}
	for _, at := range attested.FindAllStringIndex(text, -1) {
		rest := text[at[1]:]
		if endsWord(rest) && !switchedOff.MatchString(rest) {
			return true
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		if all := published.FindAllStringIndex(line, -1); all != nil && !unattested.MatchString(line[all[len(all)-1][1]:]) {
			return true
		}
		for _, one := range signers {
			if follows(line, one[0], one[1]) {
				return true
			}
		}
	}
	return false
}

// maxDistance is how many characters may stand between a program and its option.
const maxDistance = 200

// follows says whether an option stands behind the name of a program, and not too far away.
func follows(line string, program, option *regexp.Regexp) bool {
	names := program.FindAllStringIndex(line, -1)
	if names == nil {
		return false
	}
	end := -1 // of the last name in front of the option
	for _, at := range option.FindAllStringIndex(line, -1) {
		for ; len(names) > 0 && names[0][1] <= at[0]; names = names[1:] {
			if last, size := utf8.DecodeLastRuneInString(line[:names[0][0]]); (size == 0 || !characters.IsWord(last)) && endsWord(line[names[0][1]:]) {
				end = names[0][1]
			}
		}
		if end >= 0 && at[0]-end <= utf8.UTFMax*maxDistance && utf8.RuneCountInString(line[end:at[0]]) <= maxDistance {
			return true
		}
	}
	return false
}

func endsWord(rest string) bool {
	next, size := utf8.DecodeRuneInString(rest)
	return size == 0 || !characters.IsWord(next)
}

// fuzzer is a word to look for, the line that it has to stand in, and the endings of the files.
type fuzzer struct {
	word    string
	line    *regexp.Regexp
	endings []string
}

const space = characters.Space

var (
	fuzzers = []fuzzer{
		{"testing.F", regexp.MustCompile(`\A` + space + `*func` + space + `+Fuzz` + characters.Word + `*` + space + `*\(`), []string{".go"}},
		{"LLVMFuzzerTestOneInput", regexp.MustCompile(before + `LLVMFuzzerTestOneInput` + space + `*\(`), []string{".c", ".cc", ".cpp", ".cxx", ".swift"}},
		{"libfuzzer_sys", regexp.MustCompile(`\A` + space + `*(?:#\[` + characters.Word + `+\]` + space + `*)?(?:use|extern)` + after), []string{".rs"}},
		{"atheris", regexp.MustCompile(`\A` + space + `*(?:import|from)` + space + `+atheris` + after), []string{".py"}},
		{"jazzer", regexp.MustCompile(`\A` + space + `*import` + space), []string{".java", ".kt"}},
		{"fast-check", regexp.MustCompile(`(?:from|require\()` + space + `*['"]`), []string{".js", ".jsx", ".mjs", ".ts", ".tsx"}},
	}
	remark  = regexp.MustCompile(`\A` + space + `*(?://|\*|#)`)
	foreign = []string{"vendor", "third_party", "third-party", "node_modules"}

	// As in Scorecard, together with the content, because people also use these endings for text.
	programs = []string{
		".crx", ".deb", ".dex", ".dey", ".elf", ".o", ".a", ".so", ".macho", ".iso", ".class", ".jar", ".bundle", ".dylib",
		".lib", ".msi", ".dll", ".drv", ".efi", ".exe", ".ocx", ".pyc", ".pyo", ".par", ".rpm", ".wasm", ".whl",
	}
	magic = []string{"\x7fELF", "\x00asm", "!<arch>\n", "dex\n", "\xca\xfe\xba\xbe", "\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe"}
)

func baseOf(path string) string { return path[strings.LastIndexByte(path, '/')+1:] }

// endingOf a file in lower case. A dot at the beginning of the name starts no ending.
func endingOf(path string) string {
	name := strings.TrimLeft(baseOf(path), ".")
	if at := strings.LastIndexByte(name, '.'); at >= 0 {
		return characters.Lower(name[at:])
	}
	return ""
}

func isLicense(path string) bool {
	if strings.HasPrefix(path, "LICENSES/") || strings.HasPrefix(path, "LICENSE/") {
		return true
	}
	words := strings.FieldsFunc(characters.Lower(path), func(one rune) bool { return one == '-' || one == '_' || one == '.' })
	has := func(listed []string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(listed, word) })
	}
	return !strings.Contains(path, "/") && has(licenseWords) && !has(otherWords) && !slices.Contains(code, endingOf(path))
}

func fuzzing(s *snapshot.Snapshot, paths []string) ([]string, error) {
	var found []string
	known := map[string]bool{}
	add := func(path string) {
		if !known[path] {
			known[path] = true
			found = append(found, path)
		}
	}
	for _, path := range paths {
		if strings.HasPrefix(path, ".clusterfuzzlite/") {
			add(path)
		}
	}
	for _, tool := range fuzzers {
		hits, err := s.Word(tool.word)
		if err != nil {
			return nil, err
		}
		for _, hit := range hits {
			if known[hit.Path] || !slices.Contains(tool.endings, endingOf(hit.Path)) ||
				slices.ContainsFunc(strings.Split(hit.Path, "/"), func(part string) bool { return slices.Contains(foreign, part) }) {
				continue
			}
			if tool.line.MatchString(hit.Text) && (tool.word != "LLVMFuzzerTestOneInput" || !remark.MatchString(hit.Text)) {
				add(hit.Path)
			}
		}
	}
	return found, nil
}

// evidence has the files of a commit in which each criterion is met, also for "releases" and "wrapper".
type evidence map[string][]string

func evidenceIn(s *snapshot.Snapshot) (evidence, error) {
	names, err := s.Names()
	if err != nil {
		return nil, err
	}
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	var paths, wanted []string
	found := evidence{}
	add := func(name, path string, fits bool) {
		if fits {
			found[name] = append(found[name], path)
		}
	}
	for _, path := range names {
		entry := tree[path]
		if !entry.Regular() || entry.Size == 0 {
			continue
		}
		paths = append(paths, path)
		add("security-policy", path, policy.MatchString(path))
		add("license", path, isLicense(path))
		add("contributing", path, contributing.MatchString(path))
		add("updates", path, updates.MatchString(path))
		if entry.Size <= maxWorkflow && (workflow.MatchString(path) || otherCI.MatchString(path)) {
			wanted = append(wanted, path)
		}
	}
	if found["fuzzing"], err = fuzzing(s, paths); err != nil {
		return nil, err
	}
	return found, s.Each(wanted, func(path string, data []byte) {
		text, alone := "", true
		if workflow.MatchString(path) {
			text, alone = commands(data)
		} else {
			text = withoutComments(snapshot.Decode(data))
		}
		add("sast", path, alone && sast.MatchString(text)) // people often start a release by hand
		add("signing", path, isSigned(text))
		add("releases", path, release.MatchString(text))
		add("wrapper", path, wrapper.MatchString(text))
	})
}

func isProgram(path string, data []byte) bool {
	if slices.ContainsFunc(magic, func(start string) bool { return bytes.HasPrefix(data, []byte(start)) }) {
		return true
	}
	if bytes.HasPrefix(data, []byte("MZ")) {
		var place [4]byte
		copy(place[:], data[min(len(data), 60):])
		if start := uint64(binary.LittleEndian.Uint32(place[:])); start < uint64(len(data)) && bytes.HasPrefix(data[start:], []byte("PE\x00\x00")) {
			return true
		}
	}
	return slices.Contains(programs, endingOf(path)) && snapshot.IsBinary(data)
}

// programsIn these files are compiled ones. What looks like one by its name, has no ending or can be executed is opened.
func programsIn(s *snapshot.Snapshot, paths []string, wrapperIsChecked bool) ([]string, error) {
	tree, err := s.Tree()
	if err != nil {
		return nil, err
	}
	var found []string
	for _, path := range paths {
		entry, ending := tree[path], endingOf(path)
		if !entry.Regular() || ending != "" && entry.Mode != "100755" && !slices.Contains(programs, ending) {
			continue
		}
		if wrapperIsChecked && baseOf(path) == "gradle-wrapper.jar" {
			continue
		}
		data, err := s.Beginning(path, programStart)
		if err != nil {
			return nil, err
		}
		if isProgram(path, data) {
			found = append(found, path)
		}
	}
	return found, nil
}
