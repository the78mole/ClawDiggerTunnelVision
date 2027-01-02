package store

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	diagramPattern = regexp.MustCompile("(?ms)^```mermaid\n(.*?)^```$")
	tablePattern   = regexp.MustCompile(`(?ms)^    (\w+) \{\n(.*?)^    \}$`)
	linkPattern    = regexp.MustCompile(`^(\w+) \|o\.\.o\{ (\w+) : "(\w+)"$`) // only the values match
	statePattern   = regexp.MustCompile(`(?s)\bstate TEXT NOT NULL CHECK \(state IN \((.*?)\)\)`)
	commentPattern = regexp.MustCompile(`--[^\n]*`)
)

// keyOnly are the tables that a diagram shows besides its own ones, with only the column to which a line leads.
var keyOnly = []string{"INTEGER id PK", "TEXT id PK", "INTEGER comment PK"}

func page(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", "..", "docs", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func diagrams(t *testing.T, text string) (found []string) {
	t.Helper()
	for _, one := range diagramPattern.FindAllStringSubmatch(text, -1) {
		found = append(found, one[1])
	}
	if len(found) < 2 {
		t.Fatal("the overview or the details are missing")
	}
	return found
}

// linesOf a diagram that connect two tables, sorted and each once.
func linesOf(diagram string) (found []string) {
	for line := range strings.Lines(diagram) {
		if strings.Contains(line, "--") || strings.Contains(line, "..") {
			found = append(found, strings.TrimSpace(line))
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// realTables gives the columns of every table, and the lines of the foreign keys, both as Mermaid writes them.
func realTables(t *testing.T, s *Store) (tables map[string][]string, foreign []string) {
	t.Helper()
	tables = map[string][]string{}
	for _, table := range all(t.Context(), t, s, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`) {
		tables[table] = all(t.Context(), t, s, fmt.Sprintf(`SELECT type || ' ' || name ||
    CASE WHEN pk > 0 AND target IS NOT NULL THEN ' PK,FK' WHEN pk > 0 THEN ' PK' WHEN target IS NOT NULL THEN ' FK' ELSE '' END || IIF("notnull" OR pk > 0, '', ' "or NULL"')
FROM pragma_table_info('%[1]s') LEFT JOIN (SELECT "from", "table" AS target FROM pragma_foreign_key_list('%[1]s')) ON "from" = name ORDER BY cid`, table))
		foreign = append(foreign, all(t.Context(), t, s, fmt.Sprintf(`SELECT "table" || IIF("notnull" OR pk > 0, ' ||', ' |o') || '--' ||
    IIF(pk > 0 AND (SELECT COUNT(*) FROM pragma_table_info('%[1]s') WHERE pk > 0) = 1, 'o|', 'o{') || ' %[1]s : "' || name || '"'
FROM pragma_foreign_key_list('%[1]s') JOIN pragma_table_info('%[1]s') ON name = "from"`, table))...)
	}
	slices.Sort(foreign)
	return tables, foreign
}

// The diagrams of docs/database.md show the database as it is, and the text knows its version, its tables and the states of a job.
func TestDocsShowTheDatabase(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tables, foreign := realTables(t, s)
	version := all(t.Context(), t, s, "PRAGMA user_version")[0]
	jobs := commentPattern.ReplaceAllString(all(t.Context(), t, s, "SELECT sql FROM sqlite_schema WHERE name = 'jobs'")[0], "")
	states := words(statePattern.FindString(jobs), `'(\w+)'`)
	if len(tables) == 0 || len(foreign) == 0 || len(states) == 0 {
		t.Fatal("the database is not readable", tables, foreign, states)
	}
	for name, counts := range map[string]string{"database.md": "%d tables in schema version %s ", "database_de.md": "%d Tabellen in Schema-Version %s "} {
		t.Run(name, func(t *testing.T) {
			text := page(t, name)
			found := diagrams(t, text)
			overview, details := found[0], strings.Join(found[1:], "")
			showsTables(t, details, tables)
			showsLines(t, overview, details, tables, foreign)

			if want := fmt.Sprintf(counts, len(tables), version); !strings.Contains(text, want) {
				t.Errorf("the text does not say %q", want)
			}
			for table := range tables {
				if !strings.Contains(text, "- **`"+table+"`**") {
					t.Errorf("nothing explains %s", table)
				}
			}
			_, rest, _ := strings.Cut(text, "| `jobs.state` |")
			rows, _, _ := strings.Cut(rest, "\n\n")
			var explained []string
			for row := range strings.Lines(rows) {
				first, _, _ := strings.Cut(strings.TrimPrefix(row, "|"), "|")
				explained = append(explained, words(first, "`(\\w+)`")...)
			}
			if slices.Sort(explained); !slices.Equal(explained, states) {
				t.Errorf("states of a job: %q, and the database has %q", explained, states)
			}
		})
	}
}

// showsTables: every table stands in one of the detailed diagrams with all of its columns.
func showsTables(t *testing.T, details string, tables map[string][]string) {
	t.Helper()
	shown := map[string][]string{}
	for _, one := range tablePattern.FindAllStringSubmatch(details, -1) {
		var columns []string
		for line := range strings.Lines(one[2]) {
			columns = append(columns, strings.TrimSpace(line))
		}
		if len(columns) == 1 && slices.Contains(keyOnly, columns[0]) {
			if !slices.Contains(tables[one[1]], columns[0]) && !slices.Contains(tables[one[1]], columns[0]+",FK") {
				t.Errorf("%s has no column %q", one[1], columns[0])
			}
			continue
		}
		if _, twice := shown[one[1]]; twice {
			t.Errorf("%s is shown twice", one[1])
		}
		shown[one[1]] = columns
	}
	for _, table := range slices.Sorted(maps.Keys(tables)) {
		if !slices.Equal(shown[table], tables[table]) {
			t.Errorf("%s is shown as\n%q, and has\n%q", table, shown[table], tables[table])
		}
		delete(shown, table)
	}
	if len(shown) > 0 {
		t.Errorf("these tables do not exist: %q", slices.Sorted(maps.Keys(shown)))
	}
}

// showsLines: the overview has every table and every foreign key, and the details show the same lines.
func showsLines(t *testing.T, overview, details string, tables map[string][]string, foreign []string) {
	t.Helper()
	lines := linesOf(overview)
	if inDetail := linesOf(details); !slices.Equal(lines, inDetail) {
		t.Errorf("the overview has the lines\n%q, and the details\n%q", lines, inDetail)
	}
	var solid []string
	for _, line := range lines {
		link := linkPattern.FindStringSubmatch(line)
		if link == nil {
			solid = append(solid, line)
			continue
		}
		if tables[link[1]] == nil || !slices.ContainsFunc(tables[link[2]], func(column string) bool { return strings.Fields(column)[1] == link[3] }) {
			t.Errorf("no such link by value: %s", line)
		}
	}
	if !slices.Equal(solid, foreign) {
		t.Errorf("foreign keys are shown as\n%q, and are\n%q", solid, foreign)
	}
	present := words(regexp.MustCompile(`"\w+"`).ReplaceAllString(overview, ""), `\b([a-z]\w+)\b`)
	present = slices.DeleteFunc(present, func(word string) bool { return word == "erDiagram" || word == "direction" })
	if want := slices.Sorted(maps.Keys(tables)); !slices.Equal(present, want) {
		t.Errorf("the overview has the tables\n%q, and the database\n%q", present, want)
	}
}

// words that the first group of a pattern finds, sorted and each once.
func words(text, pattern string) (found []string) {
	for _, one := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
		found = append(found, one[1])
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func TestDocsShowTheSameDiagramsInBothLanguages(t *testing.T) {
	if !slices.Equal(diagrams(t, page(t, "database.md")), diagrams(t, page(t, "database_de.md"))) {
		t.Error("the diagrams of docs/database.md and docs/database_de.md differ")
	}
}
