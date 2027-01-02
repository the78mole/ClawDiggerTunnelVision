package review

import (
	"fmt"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/openssf"
)

func (f *Finding) place() string {
	if f.Line != 0 {
		return fmt.Sprintf("`%s:%d`", f.Path, f.Line)
	}
	return "`" + f.Path + "`"
}

// Markdown is the review as a text for people who have the whole result.
func (r *Result) Markdown() string {
	verdict := map[string]string{"clear": "No blocking finding", "open": "Blocking findings are open"}[r.Verdict()]
	since := ""
	if r.Since != "" {
		since = "only the part since `" + characters.First(r.Since, 12) + "`, "
	}
	lines := []string{"# Review", "", "**" + verdict + "**", "",
		fmt.Sprintf("Commit `%s`, %d reviewed lines, model `%s`, %s%.2f $, %d input tokens (%d of them from the cache), %d output tokens, %d calls",
			characters.First(r.Head, 12), r.ReviewedLines, r.Model, since, r.Cost, r.Usage.Input+r.Usage.CacheWrite+r.Usage.CacheRead, r.Usage.CacheRead,
			r.Usage.Output, r.Usage.Calls),
		"", "## Static analysers", "", "| Analyser | Files | State | Messages |", "| --- | --- | --- | --- |"}
	for _, one := range r.Reports {
		lines = append(lines, fmt.Sprintf("| %s | %d | %s | %d |", one.Tool, one.Files, one.State, len(one.Messages)))
	}
	for _, part := range []struct{ title, kind string }{{"Findings", defect}, {"Clean code", cleanCode}} {
		lines = append(lines, "", "## "+part.title, "")
		before := len(lines)
		for _, one := range r.Findings {
			if one.Kind == part.kind {
				lines = append(lines, one.markdown()...)
			}
		}
		if len(lines) == before {
			lines = append(lines, "None.")
		}
	}
	if len(r.Fixed) > 0 {
		lines = append(lines, "", "## Fixed since the earlier review", "")
		for _, one := range r.Fixed {
			line := "- " + one.Finding.place() + " " + one.Finding.named()
			if one.Reason != "" {
				line += ": " + one.Reason
			}
			lines = append(lines, line)
		}
	}
	if len(r.Criteria) > 0 {
		lines = append(lines, "", "## Criteria of the OpenSSF", "", "| Criterion | State | Note |", "| --- | --- | --- |")
		for _, one := range r.Criteria {
			files, others := openssf.FirstFiles(one.Files)
			note := strings.Join(files, ", ")
			if others > 0 {
				note += fmt.Sprintf(", %d more", others)
			}
			lines = append(lines, fmt.Sprintf("| %s | %s | %s |", openssf.Names[one.Name], openssf.States[one.State],
				strings.TrimSpace(openssf.Notes[one.Note]+" "+note)))
		}
	}
	if len(r.Requirements) > 0 {
		lines = append(append(append(lines, "", "## Requirements", "", "```text"), r.Requirements...), "```")
	}
	if len(r.Dropped) > 0 {
		lines = append(lines, "", "## Left out", "")
		for _, one := range r.Dropped {
			lines = append(lines, "- "+one.Finding.place()+" "+one.Finding.named()+": "+one.Reason)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func (f *Finding) markdown() []string {
	level, rule, text := "["+f.Severity+"] ", "", f.Text
	if f.Kind == cleanCode {
		level = ""
	}
	if f.Rule != "" {
		rule = " (" + f.Rule + ")"
	}
	if f.Origin != nil {
		rule += fmt.Sprintf(", stands since job %d", f.Origin.Job)
	}
	lines := []string{"### " + level + f.named(), "", f.place() + rule, ""}
	if f.Search == 0 {
		lines = append(lines, "Found by a fixed check, without the model.", "")
		if f.Text != f.Title {
			lines = append(lines, f.Text, "")
		}
		return lines
	}
	if f.Analyser != "" {
		text += "\n\nFirst reported by " + f.Analyser + "."
	}
	if f.Search == 2 {
		text += "\n\nFound by the second search."
	}
	return append(lines, text, "")
}
