// Package translate lets a small model translate the fixed texts of this service, once for every language. It never sees a
// text of somebody else.
//
// @relation(REV-047, scope=file)
package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/engine"
)

const system = "You translate the fixed texts of a service that reviews pull requests on GitHub with a language model."

const task = `Translate every text into %s, short and plain, in the words that developers use in this language.

- They are headings, cells of tables, names of states and sentences. "{0} open" and "new" count findings, "high" and "low" are severities, "ran" and "not installed" are states of a static analyser.
- Gaps like {0} stay, each exactly once. They may change places.
- What stands between backticks, links in Markdown and names of permissions in quotes stay as they are, and so do ClawDigger, GitHub and StrictDoc.
- No line breaks, no HTML, and no words that explain the translation.
`

var schema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["texts"],"properties":{"texts":{"type":"array","items":{` +
	`"type":"object","additionalProperties":false,"required":["number","text"],"properties":{"number":{"type":"integer"},"text":{"type":"string"}}}}}}`)

var (
	gap = regexp.MustCompile(`\{[0-9]*\}`)
	// What must stand in the translation as it is: code and links.
	kept = regexp.MustCompile("`[^`]*`|\\[[^\\]]*\\]\\([^)]*\\)")
	// Names between quotes, such as those of permissions.
	quoted = regexp.MustCompile(`"([^"]+)"`)
	// What could break the format or Markdown around it.
	harmful = regexp.MustCompile(`[{}<>@\\\x00-\x1f]|https?:`)
)

type item struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
}

// Texts asks for a translation of each text: the English one if the answer does not fit.
func Texts(ctx context.Context, policy engine.Policy, send func(context.Context, *engine.Request) (*engine.Answer, error), language string, all []string) (map[string]string, error) {
	asked := make([]item, 0, len(all))
	for number, text := range all {
		asked = append(asked, item{number, numbered(text)})
	}
	material, err := json.Marshal(asked)
	if err != nil {
		return nil, err
	}
	request, err := policy.Question(system, string(material), fmt.Sprintf(task, language), schema)
	if err != nil {
		return nil, err
	}
	answer, err := send(ctx, request)
	if err != nil {
		return nil, err
	}
	var found struct {
		Texts []item `json:"texts"`
	}
	if err := answer.JSON(&found); err != nil {
		return nil, err
	}
	translated := map[string]string{}
	for _, text := range all {
		translated[text] = text
	}
	for _, one := range found.Texts {
		if text := strings.TrimSpace(one.Text); one.Number >= 0 && one.Number < len(asked) && fits(asked[one.Number].Text, text) {
			translated[all[one.Number]] = text
		}
	}
	return translated, nil
}

// numbered puts numbers into the gaps, because the order of words differs between languages.
func numbered(text string) string {
	count := -1
	return regexp.MustCompile(`\{\}`).ReplaceAllStringFunc(text, func(string) string { count++; return fmt.Sprintf("{%d}", count) })
}

// fits says whether the translation cannot break the format or Markdown around it.
func fits(text, translated string) bool {
	gaps, given := gap.FindAllString(text, -1), gap.FindAllString(translated, -1)
	slices.Sort(gaps)
	slices.Sort(given)
	rest, before := gap.ReplaceAllString(translated, ""), gap.ReplaceAllString(text, "")
	if translated == "" || !utf8.ValidString(translated) || utf8.RuneCountInString(translated) > 3*utf8.RuneCountInString(text)+40 ||
		!slices.Equal(gaps, given) || harmful.MatchString(rest) {
		return false
	}
	for _, sign := range []string{"`", "[", "]", "|"} {
		if strings.Count(rest, sign) != strings.Count(before, sign) {
			return false
		}
	}
	if !strings.Contains(text, `"`) && strings.Contains(rest, `"`) { // some stand in attributes of HTML
		return false
	}
	fixed := kept.FindAllString(text, -1)
	for _, one := range quoted.FindAllStringSubmatch(text, -1) {
		fixed = append(fixed, one[1])
	}
	return !slices.ContainsFunc(fixed, func(one string) bool { return !strings.Contains(translated, one) })
}
