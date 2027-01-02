// Package openssf compares a repository with criteria of the OpenSSF Scorecard and Baseline, without a language model.
//
// A pull request gets a finding for what it takes away. What was missing before is no finding. The review of a whole repository
// gets a table instead. Only files count here, so a criterion that depends on settings of GitHub stays open.
package openssf

import (
	"slices"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
)

// Name of this check in findings.
const Name = "OpenSSF"

const maxShown = 10 // files for one criterion

// lost are the criteria that a change can take away: text and severity of the finding.
var lost = []struct{ rule, text, severity string }{
	{"security-policy", "The security policy is gone. Nobody can see any more how to report a vulnerability in private.", "low"},
	{"license", "The license is gone. Without one, nobody may use the code.", "low"},
	{"contributing", "The guide for contributors is gone.", "low"},
	{"updates", "The settings of Dependabot or Renovate are gone. Updates of dependencies no longer come by themselves.", "low"},
	{"fuzzing", "The fuzzing is gone.", "low"},
	{"sast", "The security analysis of the code (SAST) no longer runs in the workflows.", "medium"},
	{"signing", "The workflows still publish releases, but no longer sign them.", "medium"},
}

const program = "This file is a compiled program. Nobody can review it or see whether it belongs to the source code."

// order of the criteria in the table.
var order = []string{"security-policy", "license", "contributing", "updates", "sast", "fuzzing", "signing", "binaries", "branches"}

var (
	// Names of the criteria in the table.
	Names = map[string]string{
		"security-policy": "Security policy", "license": "License", "contributing": "Guide for contributors",
		"updates": "Automatic updates of dependencies", "sast": "Security analysis of the code (SAST)", "fuzzing": "Fuzzing",
		"signing": "Signed releases", "binaries": "No compiled programs in the repository", "branches": "Protection of the main branch",
	}
	// States of a criterion.
	States = map[string]string{"met": "met", "missing": "missing", "unknown": "cannot be seen in the files"}
	// Notes are what the table says about a criterion that is not met.
	Notes = map[string]string{
		"security-policy": "A file SECURITY.md says how to report a vulnerability in private. GitHub also takes one from " +
			"the repository .github of the account.",
		"license":      "A file LICENSE belongs in the top folder.",
		"contributing": "A file CONTRIBUTING.md explains how to contribute.",
		"updates":      "There are no settings of Dependabot or Renovate.",
		"sast":         "No workflow runs a known tool. CodeQL can also be switched on in the settings on GitHub.",
		"fuzzing":      "There is no known fuzzing tool in the code. OSS-Fuzz keeps its settings elsewhere.",
		"signing":      "The workflows publish releases, but do not sign them.",
		"no-releases":  "No workflow publishes releases.",
		"binaries":     "Nobody can review compiled programs.",
		"branches":     "This stands in the settings on GitHub, under Rules.",
	}
)

// Problem is what a change takes away, or a program that it brings along. It concerns the file as a whole.
type Problem struct {
	Rule     string
	Path     string
	Text     string // English, one of those that the package texts knows
	Severity string
}

// Criterion is a row of the table.
type Criterion struct {
	Name  string   `json:"name"`  // one of Names
	State string   `json:"state"` // one of States
	Note  string   `json:"note"`  // one of Notes, or empty
	Files []string `json:"files"` // where it stands, or the programs
}

// FirstFiles are what a table shows, and the number of the others.
func FirstFiles(files []string) (shown []string, others int) {
	count := min(len(files), maxShown)
	return files[:count], len(files) - count
}

// Worsened is what the whole change takes away, and the programs that it adds.
//
// @relation(REV-134, scope=function)
func Worsened(s *snapshot.Snapshot) ([]Problem, error) {
	change := s.WithoutSince()
	base, err := change.Reversed() // its head is the base
	if err != nil {
		return nil, err
	}
	old, err := evidenceIn(base)
	if err != nil {
		return nil, err
	}
	found, err := evidenceIn(change)
	if err != nil {
		return nil, err
	}
	var problems []Problem
	for _, one := range lost {
		if len(old[one.rule]) > 0 && len(found[one.rule]) == 0 && (one.rule != "signing" || len(found["releases"]) > 0) {
			problems = append(problems, Problem{one.rule, old[one.rule][0], one.text, one.severity})
		}
	}
	changed, err := change.ChangedFiles()
	if err != nil {
		return nil, err
	}
	renamed, err := change.RenamedFiles()
	if err != nil {
		return nil, err
	}
	before, err := base.Tree()
	if err != nil {
		return nil, err
	}
	added := slices.DeleteFunc(changed, func(path string) bool {
		_, existed := before[path]
		_, isRenamed := renamed[path]
		return existed || isRenamed
	})
	programs, err := programsIn(change, added, len(found["wrapper"]) > 0)
	for _, path := range programs {
		problems = append(problems, Problem{"binaries", path, program, "medium"})
	}
	return problems, err
}

// Criteria is the table for a whole repository.
//
// @relation(REV-135, scope=function)
func Criteria(s *snapshot.Snapshot) ([]Criterion, error) {
	found, err := evidenceIn(s)
	if err != nil {
		return nil, err
	}
	all := s.Options
	all.Only = nil
	files, err := s.With(all).ChangedFiles()
	if err != nil {
		return nil, err
	}
	programs, err := programsIn(s, files, len(found["wrapper"]) > 0)
	if err != nil {
		return nil, err
	}
	rows := make([]Criterion, 0, len(order))
	for _, name := range order {
		row := Criterion{Name: name, State: "missing", Note: name}
		switch {
		case name == "branches":
			row.State = "unknown"
		case name == "binaries":
			if row.Files = programs; len(programs) == 0 {
				row.State, row.Note = "met", ""
			}
		case len(found[name]) > 0:
			row.State, row.Note, row.Files = "met", "", found[name]
		case name == "signing" && len(found["releases"]) == 0:
			row.State, row.Note = "unknown", "no-releases"
		case name == "sast": // CodeQL has a switch on GitHub that leaves nothing in the files
			row.State = "unknown"
		}
		rows = append(rows, row)
	}
	return rows, nil
}
