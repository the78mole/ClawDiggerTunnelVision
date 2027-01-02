package analysers

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/toml"
)

// Compares the packages in Cargo.lock with the published list of vulnerabilities in Rust packages. The list belongs to the
// RustSec project (CC0, entries taken over from GitHub: CC BY 4.0). Nothing from Cargo.lock is executed or compiled.
//
// @relation(REV-078, scope=file)

const (
	maxUnpacked = 200_000_000
	maxLock     = 5_000_000
)

// advisory is an entry of the list.
type advisory struct {
	id, title  string
	patched    []string
	unaffected []string
	unsound    bool
	systems    []string
	aliases    []string
	safe       [][]requirement // patched and unaffected
}

// affects gives an error if nobody can say it.
func (a *advisory) affects(own version) (bool, error) {
	for _, wanted := range a.safe {
		if fits, err := matches(own, wanted); fits || err != nil {
			return false, err
		}
	}
	return true, nil
}

// The list --------------------------------------------------------------------

// readAdvisories gives the entries by package. Those that only say that nobody maintains a package are left out.
func readAdvisories(data []byte) (map[string][]*advisory, error) {
	unreadable := func(err error) error { return fmt.Errorf("the list cannot be read: %w", err) }
	unzipped, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, unreadable(err)
	}
	found, size := map[string][]*advisory{}, int64(0)
	for archive := tar.NewReader(io.LimitReader(unzipped, 2*maxUnpacked)); ; {
		member, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, unreadable(err)
		}
		if size += member.Size; size > maxUnpacked {
			return nil, errors.New("the list is too large")
		}
		parts := strings.Split(clean(member.Name), "/")
		if member.Typeflag != tar.TypeReg || len(parts) < 2 || parts[1] != "crates" || !strings.HasSuffix(member.Name, ".md") {
			continue
		}
		content, err := io.ReadAll(archive)
		if err != nil {
			return nil, unreadable(err)
		}
		if name, entry := readAdvisory(snapshot.Decode(content)); entry != nil {
			found[name] = append(found[name], entry)
		}
	}
	if len(found) == 0 {
		return nil, errors.New("the list is empty")
	}
	return found, nil
}

// readAdvisory gives nil for entries that do not count, and for those with an unknown spelling: they must not stop a review.
func readAdvisory(text string) (name string, found *advisory) {
	head, rest, _ := strings.Cut(strings.TrimPrefix(text, "```toml"), "\n```")
	data, err := toml.Read(head)
	if err != nil {
		return "", nil
	}
	about, _ := data.Get("advisory").(*toml.Table)
	versions, _ := data.Get("versions").(*toml.Table)
	affected, _ := data.Get("affected").(*toml.Table)
	kind, isText := about.Get("informational").(string)
	if withdrawn := about.Get("withdrawn"); withdrawn != nil && withdrawn != "" && withdrawn != false ||
		!isText && about.Get("informational") != nil || kind != "" && kind != "unsound" {
		return "", nil
	}
	found = &advisory{unsound: kind == "unsound"}
	id, hasID := about.Get("id").(string)
	name, hasName := about.Get("package").(string)
	if !hasID || !hasName || versions.Get("patched") == nil {
		return "", nil
	}
	found.id, found.title = id, name
	for _, line := range splitLines(rest) {
		if title, ok := strings.CutPrefix(line, "# "); ok {
			found.title = characters.Strip(title)
			break
		}
	}
	for _, one := range []struct {
		from *toml.Table
		name string
		to   *[]string
	}{{versions, "patched", &found.patched}, {versions, "unaffected", &found.unaffected}, {affected, "os", &found.systems}, {about, "aliases", &found.aliases}} {
		var ok bool
		if *one.to, ok = textsOf(one.from.Get(one.name)); !ok {
			return "", nil
		}
	}
	for _, text := range slices.Concat(found.patched, found.unaffected) {
		found.safe = append(found.safe, readRequirements(text))
	}
	usual, _, err := readVersion("1.0.0")
	if err == nil {
		_, err = found.affects(usual)
	}
	if err != nil {
		return "", nil
	}
	return name, found
}

func textsOf(value any) (found []string, ok bool) {
	list, isList := value.([]any)
	for _, one := range list {
		text, isText := one.(string)
		if !isText {
			return nil, false
		}
		found = append(found, text)
	}
	return found, isList || value == nil
}

// The packages ----------------------------------------------------------------

// The sources that mean crates.io.
var cratesIO = []string{"registry+https://github.com/rust-lang/crates.io-index", "sparse+https://index.crates.io/"}

type crate struct{ name, version string }

// placed is a package with the line of its version.
type placed struct {
	crate
	line int
}

// cratesIn a lock file are all from crates.io. An error means that nobody can say which packages the file names.
func cratesIn(data []byte) ([]placed, error) {
	if len(data) > maxLock {
		return nil, errors.New("too large")
	}
	text := snapshot.Decode(data)
	lock, err := toml.Read(text)
	if err != nil {
		return nil, fmt.Errorf("no lock file: %w", err)
	}
	entries, ok := tablesOf(lock.Get("package"))
	if !ok {
		return nil, errors.New("no lock file: the packages are no tables")
	}
	lines := map[crate]int{}
	for _, entry := range entries {
		if source, _ := entry.Get("source").(string); !slices.Contains(cratesIO, source) {
			continue
		}
		name, hasName := entry.Get("name").(string)
		version, hasVersion := entry.Get("version").(string)
		if !hasName || !hasVersion {
			return nil, errors.New("no lock file: a name or a version is missing or no text")
		}
		lines[crate{name, version}] = 0
	}
	findLines(text, lines)
	found := make([]placed, 0, len(lines))
	for one, line := range lines {
		// TOML allows other ways to write the same. No package may get lost by that, only its line.
		found = append(found, placed{one, max(line, 1)})
	}
	slices.SortFunc(found, func(a, b placed) int { return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.version, b.version)) })
	return found, nil
}

func tablesOf(value any) ([]*toml.Table, bool) {
	switch value := value.(type) {
	case nil:
		return nil, true
	case *toml.Tables:
		return value.All, true
	case []any:
		var found []*toml.Table
		for _, one := range value {
			table, ok := one.(*toml.Table)
			if !ok {
				return nil, false
			}
			found = append(found, table)
		}
		return found, true
	case *toml.Table:
		return nil, !value.Has()
	case string:
		return nil, value == ""
	}
	return nil, false
}

// findLines looks for the first place of every package, as cargo writes it.
func findLines(text string, lines map[crate]int) {
	name, number := "", 0
	for line := range strings.SplitSeq(text, "\n") {
		number++
		if strings.HasPrefix(characters.Strip(line), "[") {
			name = ""
			continue
		}
		field, value := fieldIn(line)
		switch field {
		case "name":
			name = value
		case "version":
			if before, wanted := lines[crate{name, value}]; wanted && before == 0 {
				lines[crate{name, value}] = number
			}
		}
	}
}

// fieldIn a line such as: version = "1.0" # comment
func fieldIn(line string) (field, value string) {
	before, after, found := strings.Cut(line, "=")
	field, after = characters.Strip(before), strings.TrimLeftFunc(after, characters.IsSpace)
	if !found || field != "name" && field != "version" || after == "" || after[0] != '"' && after[0] != '\'' {
		return "", ""
	}
	mark, text := after[0], after[1:]
	for at := 0; ; at++ {
		next := strings.IndexByte(text[at:], mark)
		if next < 0 {
			return "", ""
		}
		at += next
		if rest := strings.TrimLeftFunc(text[at+1:], characters.IsSpace); rest == "" || rest[0] == '#' {
			return field, text[:at]
		}
	}
}

// compareRust prints one object per package with a known vulnerability, and one without "id" per file that cannot be read.
// The first argument is the list. code: 2 if there is no usable list.
func compareRust(arguments []string, to io.Writer) (code int, err error) {
	if len(arguments) == 0 {
		return 1, errors.New("the list is missing")
	}
	type lock struct {
		file   string
		crates []placed
	}
	var locks []lock
	for _, file := range arguments[1:] {
		data, err := os.ReadFile(file)
		if err != nil {
			return 1, err
		}
		crates, unreadable := cratesIn(data)
		if unreadable != nil {
			if _, err := fmt.Fprintf(to, "{\"file\": %s, \"line\": 1, \"id\": \"\", \"reason\": %s}\n", quote(file), quote(unreadable.Error())); err != nil {
				return 1, err
			}
		}
		if len(crates) > 0 {
			locks = append(locks, lock{file, crates})
		}
	}
	if len(locks) == 0 {
		return 0, nil
	}
	data, err := os.ReadFile(path.Clean(arguments[0]))
	if err != nil {
		return 2, err
	}
	known, err := readAdvisories(data)
	if err != nil {
		return 2, err
	}
	for _, one := range locks {
		for _, used := range one.crates {
			if err := compareCrate(one.file, used, known[used.name], to); err != nil {
				return 1, err
			}
		}
	}
	return 0, nil
}

func compareCrate(file string, used placed, known []*advisory, to io.Writer) error {
	if len(known) == 0 {
		return nil
	}
	own, _, unreadable := readVersion(used.version) // Cargo itself would not accept such a version
	for _, one := range known {
		if len(one.safe) > 0 {
			if unreadable != nil {
				continue
			}
			if affected, err := one.affects(own); !affected || err != nil {
				continue
			}
		}
		_, err := fmt.Fprintf(to, "{\"file\": %s, \"line\": %d, \"package\": %s, \"version\": %s, \"id\": %s, \"title\": %s, \"fixed\": %s, "+
			"\"systems\": %s, \"aliases\": %s, \"unsound\": %t}\n", quote(file), used.line, quote(used.name), quote(used.version), quote(one.id),
			quote(one.title), quoteAll(one.patched), quoteAll(one.systems), quoteAll(one.aliases), one.unsound)
		if err != nil {
			return err
		}
	}
	return nil
}
