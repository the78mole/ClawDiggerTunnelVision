package kicad

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
)

const maxText = 100 // characters

// short is the text in one line, with single spaces, and cut if it is long.
func short(text string) string {
	var out strings.Builder
	count, space := 0, false
	for _, r := range text {
		if characters.IsSpace(r) {
			space = count > 0
			continue
		}
		if space {
			if count == maxText {
				return out.String() + "…"
			}
			out.WriteByte(' ')
			count, space = count+1, false
		}
		if count == maxText {
			return out.String() + "…"
		}
		out.WriteRune(r)
		count++
	}
	return out.String()
}

// quoted text, in which every character can be seen.
func quoted(text string) string {
	quote := '\''
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		quote = '"'
	}
	var out strings.Builder
	out.WriteRune(quote)
	for _, r := range text {
		switch {
		case r == quote || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case unicode.IsPrint(r):
			out.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\U%08x`, r)
		}
	}
	out.WriteRune(quote)
	return out.String()
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

// number in a text: with decimal digits of any script, single underscores between them, an exponent, or "inf" and "nan".
func number(text string) (float64, bool) {
	text = strings.TrimFunc(text, unicode.IsSpace)
	if len(text) == 0 || text[0] < utf8.RuneSelf && !strings.ContainsRune("+-.0123456789iInN", rune(text[0])) {
		return 0, false // most of what is asked for is a word
	}
	text = strings.Map(asciiDigit, text)
	sign := 1.0
	if text[0] == '+' || text[0] == '-' {
		if text[0] == '-' {
			sign = -1
		}
		text = text[1:]
	}
	switch strings.ToLower(text) {
	case "inf", "infinity":
		return math.Inf(int(sign)), true
	case "nan":
		return math.NaN(), true
	}
	mantissa, exponent, minus := text, "0", ""
	if at := strings.IndexAny(text, "eE"); at >= 0 {
		mantissa, exponent = text[:at], text[at+1:]
		if strings.HasPrefix(exponent, "-") {
			minus, exponent = "-", exponent[1:]
		} else {
			exponent = strings.TrimPrefix(exponent, "+")
		}
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	if whole == "" && fraction == "" || whole != "" && !digits(whole) || fraction != "" && !digits(fraction) || !digits(exponent) {
		return 0, false
	}
	// As 0.ddd with an exponent of its own, so that no number of zeros can be too much for strconv.
	whole, fraction = strings.ReplaceAll(whole, "_", ""), strings.ReplaceAll(fraction, "_", "")
	all := whole + fraction
	kept := strings.TrimLeft(all, "0")
	if kept == "" {
		return math.Copysign(0, sign), true
	}
	power, _ := strconv.Atoi(minus + strings.ReplaceAll(exponent, "_", "")) // the largest one if it is too large
	power = max(-maxFile*10, min(maxFile*10, power)) + len(whole) - (len(all) - len(kept))
	value, _ := strconv.ParseFloat("0."+kept+"e"+strconv.Itoa(max(-9999, min(9999, power))), 64) // infinite if it is too large
	return math.Copysign(value, sign), true
}

// digits with single underscores between them.
func digits(text string) bool {
	before := byte('_')
	for i := range len(text) {
		if one := text[i]; one != '_' && (one < '0' || one > '9') || one == '_' && before == '_' {
			return false
		}
		before = text[i]
	}
	return before != '_'
}

// asciiDigit for a decimal digit of any script. What is neither ASCII nor a digit can be in no number.
func asciiDigit(r rune) rune {
	if r < utf8.RuneSelf {
		return r
	}
	for _, span := range unicode.Nd.R16 {
		if r >= rune(span.Lo) && r <= rune(span.Hi) {
			return '0' + (r-rune(span.Lo))%10
		}
	}
	for _, span := range unicode.Nd.R32 {
		if r >= rune(span.Lo) && r <= rune(span.Hi) {
			return '0' + (r-rune(span.Lo))%10 //nolint:gosec // code points fit
		}
	}
	return '?'
}

// general form of a number with six digits.
func general(value float64) string { return formatted(value, 'g', 6) }

// fixed form with one digit after the point.
func fixed(value float64) string { return formatted(value, 'f', 1) }

func formatted(value float64, form byte, digits int) string {
	switch {
	case math.IsNaN(value):
		return "nan"
	case math.IsInf(value, 1):
		return "inf"
	case math.IsInf(value, -1):
		return "-inf"
	}
	return strconv.FormatFloat(value, form, digits, 64)
}

// key is the same for two lists only if they have the same content. same gives the form of a text that counts.
func (n node) key(same func(string) string) string {
	var out strings.Builder
	n.write(&out, same)
	return out.String()
}

func (n node) write(out *strings.Builder, same func(string) string) {
	if !n.exists() {
		return
	}
	if text, ok := n.value(); ok {
		writeText(out, same(text))
		return
	}
	out.WriteByte('(')
	for one := range n.parts() {
		one.write(out, same)
	}
	out.WriteByte(')')
}

// writeText with its length, so that no text looks like the end of it.
func writeText(out *strings.Builder, text string) {
	out.WriteString(strconv.Itoa(len(text)))
	out.WriteByte(':')
	out.WriteString(text)
}

func asWritten(text string) string { return text }

// asNumber makes numbers equal that are only written in another way.
func asNumber(text string) string {
	if value, ok := number(text); ok {
		return general(value)
	}
	return text
}

// shape of a list or text for a person. Numbers are written as in asNumber.
func (n node) shape() string {
	if text, ok := n.value(); ok {
		return asNumber(text)
	}
	var out strings.Builder
	out.WriteByte('(')
	n.writePlain(&out, 0, asNumber)
	out.WriteByte(')')
	return out.String()
}

// tuple is the form of a list where only a text is expected.
func (n node) tuple() string {
	if text, ok := n.value(); ok {
		return quoted(asNumber(text))
	}
	var found []string
	for one := range n.parts() {
		found = append(found, one.tuple())
	}
	if len(found) == 1 {
		return "(" + found[0] + ",)"
	}
	return "(" + strings.Join(found, ", ") + ")"
}

// plain is the content of a list in one line, as in the file. Empty: there is no such list.
func (n node) plain() string {
	if !n.exists() {
		return ""
	}
	var out strings.Builder
	n.writePlain(&out, 1, asWritten)
	if out.Len() == 0 {
		return "yes"
	}
	return short(out.String())
}

// writePlain leaves out the first parts.
func (n node) writePlain(out *strings.Builder, without int, same func(string) string) {
	number := 0
	for one := range n.parts() {
		if number > without {
			out.WriteByte(' ')
		}
		if number++; number <= without {
			continue
		}
		if text, ok := one.value(); ok {
			out.WriteString(same(text))
			continue
		}
		out.WriteByte('(')
		one.writePlain(out, 0, same)
		out.WriteByte(')')
	}
}
