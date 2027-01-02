// Package publish writes the reviewer's guide and the review as text for the platform, and brings it there.
//
// The model has read text of strangers, so its answers may contain what a stranger wants to see here. Everything from it goes
// through safe, which takes away what has an effect on the platform: mentions, links, images and HTML.
package publish

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/texts"
)

const (
	maxBody = 60_000 // GitHub refuses comments with more than 65536 characters
	// Characters of one text and of one title or cell. safe makes them at most five times as long.
	maxText = 4_000
	maxLine = 300
)

var (
	code    = regexp.MustCompile("(?ms)^```[^\\n`]*\\n.*?\\n```$|`[^`\\n]+`")
	address = regexp.MustCompile(`(?i)(https?|ftp|mailto|xmpp|www)([:.])`)
	signs   = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "`", "'")
	// Not with a backslash, because the text could bring one along that takes the effect from it.
	markdown = strings.NewReplacer(`\`, "&#92;", "[", "&#91;", "]", "&#93;", "~", "&#126;")
	quotes   = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;")
)

// An invisible space.
const gap = "\u200b"

// safe keeps paragraphs, lists, emphasis and code, and takes the effect from everything else. The result must never be cut:
// the rest of a piece of code could come alive.
func safe(text string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\r\n", "\n"), "\r", "\n")
	text = cut(text, maxText)
	var out strings.Builder
	end := 0
	for _, at := range code.FindAllStringIndex(text, -1) {
		out.WriteString(harmless(text[end:at[0]]))
		part := text[at[0]:at[1]]
		if strings.HasPrefix(part, "```") {
			part = block(part)
		}
		out.WriteString(part)
		end = at[1]
	}
	out.WriteString(harmless(text[end:]))
	return out.String()
}

func cut(text string, most int) string {
	if utf8.RuneCountInString(text) <= most {
		return text
	}
	return string([]rune(text)[:most]) + " …"
}

// block of code that nothing inside can end.
func block(text string) string {
	language, body, _ := strings.Cut(text[3:len(text)-3], "\n")
	if strings.ContainsFunc(language, func(r rune) bool { return !isWord(r) && r != '+' && r != '-' }) {
		language = ""
	}
	return "```" + language + "\n" + strings.ReplaceAll(body, "```", "'''") + "```"
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

func harmless(text string) string {
	// An invisible space after the first character is enough against links, mentions and references.
	text = address.ReplaceAllString(signs.Replace(text), "$1"+gap+"$2")
	var out strings.Builder
	for at, r := range text {
		out.WriteRune(r)
		if next, _ := utf8.DecodeRuneInString(text[at+utf8.RuneLen(r):]); (r == '@' || r == '#') && isWord(next) {
			out.WriteString(gap)
		}
	}
	return markdown.Replace(out.String())
}

// fields are the words between spaces of any kind.
func fields(text string) []string {
	return strings.FieldsFunc(strings.ToValidUTF8(text, "\uFFFD"), func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f })
}

// short is in one line.
func short(text string) string { return cut(strings.Join(fields(text), " "), maxLine) }

// line is for headings and lists.
func line(text string) string { return safe(short(text)) }

func cell(text string) string { return strings.ReplaceAll(line(text), "|", `\|`) }

func asCode(text string) string { return "`" + strings.ReplaceAll(short(text), "`", "'") + "`" }

var quoted = regexp.MustCompile("`([^`]+)`")

// asHTML is one line for the title of a block that can be folded, where Markdown has no effect.
func asHTML(text string) string {
	text = short(text)
	var out strings.Builder
	end := 0
	for _, at := range quoted.FindAllStringSubmatchIndex(text, -1) {
		out.WriteString(harmless(text[end:at[0]]) + "<code>" + quotes.Replace(text[at[2]:at[3]]) + "</code>")
		end = at[1]
	}
	return out.String() + harmless(text[end:])
}

// escape a path for an address.
func escape(path string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for _, b := range []byte(path) {
		if b == '/' || b == '_' || b == '.' || b == '-' || b == '~' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' {
			out.WriteByte(b)
		} else {
			out.Write([]byte{'%', hex[b>>4], hex[b&15]})
		}
	}
	return out.String()
}

// fitting gives as many whole blocks from the start as there is room for.
func fitting(blocks []string, room int, t texts.Texts) []string {
	for i, one := range blocks {
		if room -= utf8.RuneCountInString(one) + 1; room < 0 {
			return append(blocks[:i:i], "", t.Say("The rest is cut off."))
		}
	}
	return blocks
}

// filled puts as many blocks between the start and the end as there is room for. Those two always have their place.
func filled(start, blocks, end []string, t texts.Texts) string {
	room := maxBody
	for _, one := range start {
		room -= utf8.RuneCountInString(one) + 1
	}
	for _, one := range end {
		room -= utf8.RuneCountInString(one) + 1
	}
	all := append(start[:len(start):len(start)], fitting(blocks, room, t)...)
	return strings.Join(append(all, end...), "\n")
}

func details(title, body string, unfolded bool) string {
	open := ""
	if unfolded {
		open = " open"
	}
	return "\n<details" + open + "><summary>" + title + "</summary>\n\n" + body + "\n\n</details>"
}
