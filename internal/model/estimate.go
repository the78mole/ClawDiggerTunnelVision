package model

import (
	"fmt"
	"math"
	"slices"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
)

// Done is a finished review.
type Done struct {
	Lines int
	Cost  money.Money
}

// The model of the first reviews on a server, from which the guess is.
const reference = "claude-sonnet-5-6"

// Cost of a part of a whole repository, compared to a review with as many lines. Measured with 7 parts of two repositories.
const shareOfPart = 0.75

// guess in dollars, without any experience.
func guess(name string, lines int) float64 {
	return (0.70 + 0.0004*float64(lines)) * float64(prices[name].output) / float64(prices[reference].output)
}

// Estimate what a review costs without batches. Most of it is reading the files around the change, so even a small one is
// not cheap. Once three reviews with the model are there, they say how good the guess is.
//
// @relation(REV-026, scope=function)
func Estimate(name string, lines int, earlier []Done) (money.Money, error) {
	if _, known := prices[name]; !known || lines < 0 {
		return 0, fmt.Errorf("no estimate for %d lines with %q", lines, name)
	}
	var ratios []float64
	for _, one := range earlier {
		if one.Cost > 0 { // without the model, a review costs nothing
			ratios = append(ratios, float64(one.Cost)/float64(money.Dollar)/guess(name, one.Lines))
		}
	}
	usual := 1.0
	if count := len(ratios); count >= 3 {
		slices.Sort(ratios)
		usual = (ratios[(count-1)/2] + ratios[count/2]) / 2
	}
	return money.Money(math.Ceil(guess(name, lines) * usual * float64(money.Dollar))), nil
}

// EstimatePart says what a part of a whole repository costs without batches. Reviews of pull requests are no guide here, because
// many of them only look at a small push. The parts are added up, so the total has to fit and not the usual part.
//
// @relation(REV-026, scope=function)
func EstimatePart(name string, lines int, earlier []Done) (money.Money, error) {
	if _, known := prices[name]; !known || lines < 0 {
		return 0, fmt.Errorf("no estimate for %d lines with %q", lines, name)
	}
	share := shareOfPart
	if len(earlier) >= 3 {
		var cost, guessed float64
		for _, one := range earlier {
			cost += float64(one.Cost) / float64(money.Dollar)
			guessed += guess(name, one.Lines)
		}
		share = cost / guessed
	}
	return money.Money(math.Ceil(guess(name, lines) * share * float64(money.Dollar))), nil
}
