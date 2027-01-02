// Package command reads commands in comments, such as "@clawdigger review deep".
//
// Everybody can write a comment. So a command is one line with fixed words, and the service asks the platform for the role
// of its author before it does anything.
//
// @relation(REV-009, scope=file)
package command

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Names of the commands. "help" also stands for everything that is none.
var names = []string{"review", "guide", "resolve", "help"}

// Command that somebody has written.
type Command struct {
	Name  string `json:"name"`
	Deep  bool   `json:"deep"`
	Force bool   `json:"force"`
}

func (c Command) String() string {
	words := []string{c.Name}
	if c.Deep {
		words = append(words, "deep")
	}
	if c.Force {
		words = append(words, "force")
	}
	return strings.Join(words, " ")
}

var (
	lineEnd = regexp.MustCompile(`\r\n?|\n`)
	// Only a line without further text closes a block, and one with "`" behind the marks opens none.
	fence = regexp.MustCompile("^ {0,3}(?:(`{3,})([^`]*)|(~{3,})(.*))$")
)

// Parse gives the first command of a comment, and nil if no line begins with the name of the bot. Quoted lines and blocks
// of code are left out, so an answer does not repeat the command.
func Parse(text, bot string) *Command {
	open := ""
	for _, line := range lineEnd.Split(text, -1) {
		if mark := fence.FindStringSubmatch(line); mark != nil {
			marks, more := mark[1]+mark[3], mark[2]+mark[4]
			if open == "" {
				open = marks
			} else if strings.HasPrefix(marks, open) && strings.Trim(more, " \t") == "" {
				open = ""
			}
			continue
		}
		if open != "" {
			continue
		}
		if rest, found := afterMention(line, bot); found {
			return read(rest)
		}
	}
	return nil
}

// afterMention gives what stands behind the name of the bot, if the line begins with it.
func afterMention(line, bot string) (string, bool) {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 || bot == "" {
		return "", false
	}
	for _, name := range []string{"@" + bot + "[bot]", "@" + bot} {
		if len(rest) < len(name) || !strings.EqualFold(rest[:len(name)], name) {
			continue
		}
		after := rest[len(name):]
		// Otherwise it is the name of somebody else, which only begins in the same way.
		if next, _ := utf8.DecodeRuneInString(after); next == '-' || next == '_' || unicode.IsLetter(next) || unicode.IsNumber(next) {
			continue
		}
		return strings.TrimLeft(after, " \t,:"), true
	}
	return "", false
}

func read(rest string) *Command {
	words := strings.Fields(strings.TrimRight(strings.ToLower(rest), " .!"))
	if len(words) == 0 {
		return &Command{Name: "help"}
	}
	found := Command{Name: words[0]}
	if !slices.Contains(names, found.Name) || len(words) > 1 && found.Name != "review" {
		return &Command{Name: "help"}
	}
	for _, word := range words[1:] {
		switch word {
		case "deep":
			found.Deep = true
		case "force":
			found.Force = true
		default:
			return &Command{Name: "help"}
		}
	}
	return &found
}
