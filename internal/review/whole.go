package review

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/kicad"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/report"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/snapshot"
	translated "github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/vulnerabilities"
)

// A whole repository does not fit into one conversation with the model. So every part holds some files, which the model reads as a
// whole, and it can look up everything else.

const (
	// The largest part. One file can be larger, up to maxFile.
	partLines = 2000
	partBytes = 120_000
	partFiles = 100
	// maxFile is the size from which a file is left out, because it would fill the conversation.
	maxFile = 400_000
)

// Data are files that a review does not read. A change that only has these and generated files is skipped.
var Data = []string{"**/*.csv", "**/*.tsv", "**/*.parquet", "**/*.ndjson", "**/*.geojson"}

// drawings are files that nobody reads as text.
const drawings = "**/*.svg"

// Whole is the snapshot of a repository without a change. files are those of a part, without any it has all.
func Whole(ctx context.Context, repository, head string, settings *config.Review, files []string) (*snapshot.Snapshot, error) {
	return snapshot.Whole(ctx, repository, head, snapshot.Options{Ignore: append(slices.Concat(settings.Ignore, Data), drawings), Only: files})
}

// Part of a whole repository.
type Part struct {
	Lines int      `json:"lines"`
	Files []string `json:"files"`
}

// Split gives the parts, and the files that are too large. Neighbours in the tree stay together.
//
// @relation(REV-052, scope=function)
func Split(s *snapshot.Snapshot, settings *config.Review) (parts []Part, large []string, err error) {
	counts, err := s.LineCounts()
	if err != nil {
		return nil, nil, err
	}
	tree, err := s.Tree()
	if err != nil {
		return nil, nil, err
	}
	part, size := Part{}, 0
	for _, one := range counts {
		if !tree[one.Path].Regular() || one.Lines == 0 {
			continue
		}
		lines, length, err := sizeOf(s, one, tree[one.Path].Size, settings)
		if err != nil {
			return nil, nil, err
		}
		if length > maxFile {
			large = append(large, one.Path)
			continue
		}
		if len(part.Files) > 0 && (part.Lines+lines > partLines || size+length > partBytes || len(part.Files) == partFiles) {
			parts = append(parts, part)
			part, size = Part{}, 0
		}
		part.Files = append(part.Files, one.Path)
		part.Lines, size = part.Lines+lines, size+length
	}
	if len(part.Files) > 0 {
		parts = append(parts, part)
	}
	return parts, large, nil
}

// sizeOf gives the lines and bytes that the model gets of a file, which are few for a board that is described in words.
//
// @relation(REV-061, scope=function)
func sizeOf(s *snapshot.Snapshot, one snapshot.Count, size int, settings *config.Review) (lines, length int, err error) {
	if slices.Contains(settings.Rules, "kicad") && kicad.IsDescribed(one.Path) {
		options := s.Options
		options.Only = []string{one.Path}
		change, err := kicad.Read(s.With(options))
		if err != nil {
			return 0, 0, err
		}
		if len(change.Lines) > 0 {
			for _, line := range change.Lines {
				length += len(line) + 1
			}
			return len(change.Lines), length, nil
		}
	}
	return one.Lines, size, nil
}

// Combine makes one review of the results of the parts. The requirements and the packages are checked here, once for all.
//
// @relation(REV-052, REV-120, scope=function)
func Combine(ctx context.Context, parts []json.RawMessage, s *snapshot.Snapshot, settings *config.Review, t translated.Texts,
	packages *vulnerabilities.Finder,
) (*Result, error) {
	if len(parts) == 0 {
		return nil, errors.New("there is no part to combine")
	}
	type place struct {
		kind, path string
		line       int
		rule       string
	}
	type origin struct{ part, at int }
	var result *Result
	seen := map[place]origin{}
	for number, raw := range parts {
		var part Result
		if err := json.Unmarshal(raw, &part); err != nil {
			return nil, err
		}
		if result == nil {
			result = newResult(part.Model, s.Base, s.Head)
		}
		result.ReviewedLines += part.ReviewedLines
		result.Cost += part.Cost
		result.Usage.add(part.Usage)
		for _, one := range part.Reports {
			result.join(one)
		}
		for _, one := range part.Findings {
			// A defect between two files can be found from both sides, that is in two parts.
			where := place{one.Kind, one.Path, one.Line, one.Rule}
			first, known := seen[where]
			if !known {
				first = origin{number, len(result.Findings)}
				seen[where] = first
			}
			if first.part == number {
				result.Findings = append(result.Findings, one)
				continue
			}
			kept := &result.Findings[first.at]
			kept.Security = kept.Security || one.Security
			result.drop(one, "another part has already reported this place")
		}
		result.Dropped = append(result.Dropped, part.Dropped...)
	}
	return result, addFacts(ctx, s, settings, t, result, packages)
}

// join adds the report of a part to the one of the same tool.
func (r *Result) join(one report.Report) {
	at := slices.IndexFunc(r.Reports, func(other report.Report) bool { return other.Tool == one.Tool })
	if at < 0 {
		at = len(r.Reports)
		r.Reports = append(r.Reports, report.Report{Tool: one.Tool, State: "ran", Messages: []report.Message{}})
	}
	to := &r.Reports[at]
	to.Files += one.Files
	to.Messages = append(to.Messages, one.Messages...)
	if one.State != "ran" {
		to.State = one.State
	}
}
