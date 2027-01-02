package analysers

import (
	"cmp"
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
)

// Versions of Rust packages and requirements for them, such as ">= 1.2, < 2".
// See https://semver.org/#spec-item-11 and https://doc.rust-lang.org/cargo/reference/specifying-dependencies.html

var versionForm = regexp.MustCompile(`^(\p{Nd}+)(?:\.(\p{Nd}+))?(?:\.(\p{Nd}+))?(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

var errVersion = errors.New("no version")

// version is what versions are sorted by.
type version struct {
	numbers [3]*big.Int
	trial   []trialPart
	isTrial bool // trial versions come before the release
}

// trialPart is a number or a word. Numbers come first.
type trialPart struct {
	number *big.Int // nil: a word
	word   string
}

// readVersion also says how many of the three numbers are given.
func readVersion(text string) (found version, given int, err error) {
	match := versionForm.FindStringSubmatch(text)
	if match == nil {
		return version{}, 0, errVersion
	}
	for i, part := range match[1:4] {
		found.numbers[i] = new(big.Int)
		if part == "" {
			continue
		}
		if found.numbers[i], err = wholeNumber(part); err != nil {
			return version{}, 0, err
		}
		given++
	}
	for part := range strings.SplitSeq(match[4], ".") {
		if part == "" {
			continue
		}
		one := trialPart{word: part}
		if strings.Trim(part, "0123456789") == "" {
			if one.number, err = wholeNumber(part); err != nil {
				return version{}, 0, err
			}
			one.word = ""
		}
		found.trial = append(found.trial, one)
	}
	found.isTrial = len(found.trial) > 0
	return found, given, nil
}

func wholeNumber(digits string) (*big.Int, error) {
	digits = ascii(digits)
	if len(digits) > maxDigits {
		return nil, errVersion
	}
	found, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return nil, errVersion
	}
	return found, nil
}

func (v version) compare(other version) int {
	for i, one := range v.numbers {
		if order := one.Cmp(other.numbers[i]); order != 0 {
			return order
		}
	}
	if v.isTrial != other.isTrial {
		if v.isTrial {
			return -1
		}
		return 1
	}
	return slices.CompareFunc(v.trial, other.trial, func(a, b trialPart) int {
		switch {
		case a.number != nil && b.number != nil:
			return a.number.Cmp(b.number)
		case a.number != nil:
			return -1
		case b.number != nil:
			return 1
		}
		return cmp.Compare(a.word, b.word)
	})
}

// requirement is one bound, such as ">= 1.2".
type requirement struct {
	sign       string
	bound      version
	given      int
	unreadable bool
}

func readRequirements(text string) []requirement {
	var found []requirement
	for part := range strings.SplitSeq(text, ",") {
		one := requirement{sign: "^"}
		part = characters.Strip(part)
		for _, sign := range []string{">=", "<=", ">", "<", "=", "^", "~"} {
			if rest, ok := strings.CutPrefix(part, sign); ok {
				one.sign, part = sign, strings.TrimLeftFunc(rest, characters.IsSpace)
				break
			}
		}
		var err error
		one.bound, one.given, err = readVersion(part)
		one.unreadable = err != nil
		found = append(found, one)
	}
	return found
}

// matches says whether a version fits all of them. An unreadable one only gives an error if the result depends on it.
func matches(own version, wanted []requirement) (bool, error) {
	for _, one := range wanted {
		if one.unreadable {
			return false, errVersion
		}
		if !one.fits(own) {
			return false, nil
		}
	}
	return true, nil
}

func (r requirement) fits(own version) bool {
	order := own.compare(r.bound)
	switch {
	case r.sign == ">=":
		return order >= 0
	case r.sign == ">":
		return order > 0
	case r.sign == "<":
		return order < 0
	case r.sign == "<=":
		return order <= 0
	case r.sign == "=" && r.given == 3:
		return order == 0
	}
	return order >= 0 && own.compare(r.next()) < 0
}

// next is the first version that "^" or "~" or an incomplete "=" does not cover any more.
func (r requirement) next() version {
	place := r.given - 1
	switch r.sign {
	case "^":
		for i := range r.given {
			if r.bound.numbers[i].Sign() != 0 {
				place = i
				break
			}
		}
	case "~":
		place = min(r.given, 2) - 1
	}
	after := version{isTrial: true} // also before its trial versions
	for i := range after.numbers {
		after.numbers[i] = new(big.Int)
		if i < place {
			after.numbers[i].Set(r.bound.numbers[i])
		} else if i == place {
			after.numbers[i].Add(r.bound.numbers[i], big.NewInt(1))
		}
	}
	return after
}
