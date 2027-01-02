// Package texts has the fixed texts of reviews, checks and answers in other languages. English and German are part of the
// program. For every other language, a small model translates them once.
//
// @relation(REV-047, scope=file)
package texts

import (
	_ "embed" // for the table
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

//go:embed german.json
var table []byte

var german = func() map[string]string {
	found := map[string]string{}
	if err := json.Unmarshal(table, &found); err != nil {
		panic("german.json is part of the program: " + err.Error())
	}
	return found
}()

// Texts in one language. What is not known stays English.
type Texts struct {
	known  map[string]string
	german bool
}

// IsGerman says whether the German texts are meant.
func IsGerman(language string) bool {
	language = strings.ToLower(language)
	return strings.HasPrefix(language, "german") || strings.HasPrefix(language, "deutsch")
}

// New gives the texts of a language, with the translations that are known.
func New(language string, known map[string]string) Texts {
	isGerman := IsGerman(language)
	if isGerman {
		known = german
	}
	return Texts{known, isGerman}
}

// Missing are the texts that a model has to translate, always in the same order.
func (t Texts) Missing(language string) []string {
	if t.german || strings.HasPrefix(strings.ToLower(language), "english") {
		return nil
	}
	var missing []string
	for text := range german {
		if _, known := t.known[text]; !known {
			missing = append(missing, text)
		}
	}
	slices.Sort(missing)
	return missing
}

// German says whether these are the German texts.
func (t Texts) German() bool { return t.german }

// Number with so many digits after the point, and a mark for thousands.
func (t Texts) Number(value float64, digits int) string {
	text := strconv.FormatFloat(value, 'f', digits, 64)
	sign, text := text[:len(text)-len(strings.TrimPrefix(text, "-"))], strings.TrimPrefix(text, "-")
	whole, rest, _ := strings.Cut(text, ".")
	for at := len(whole) - 3; at > 0; at -= 3 {
		whole = whole[:at] + "," + whole[at:]
	}
	if digits > 0 {
		whole += "." + rest
	}
	if t.german {
		whole = strings.NewReplacer(",", ".", ".", ",").Replace(whole)
	}
	return sign + whole
}

// Say a text with these values in its gaps, {} or {0}. The values are never read as texts with gaps.
func (t Texts) Say(text string, values ...any) string {
	if translated, ok := t.known[text]; ok {
		text = translated
	}
	var out strings.Builder
	for next := 0; ; next++ {
		before, rest, found := strings.Cut(text, "{")
		place, after, closed := strings.Cut(rest, "}")
		if !found || !closed {
			out.WriteString(text)
			return out.String()
		}
		out.WriteString(before)
		at, err := next, error(nil)
		if place != "" {
			at, err = strconv.Atoi(place)
		}
		if err == nil && at >= 0 && at < len(values) {
			fmt.Fprint(&out, values[at])
		} else { // no gap of ours
			out.WriteString("{" + place + "}")
		}
		text = after
	}
}
