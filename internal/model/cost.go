package model

import (
	"fmt"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
)

// Usage of one request, in tokens.
type Usage struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Write     int64 `json:"write"`      // into the cache
	WriteHour int64 `json:"write_hour"` // part of Write that is kept for an hour
	Read      int64 `json:"read"`       // from the cache
}

// In cents per million tokens. Source: https://platform.claude.com/docs/en/about-claude/pricing
type price struct{ input, output, read int64 }

var prices = map[string]price{
	"claude-sonnet-5-6": {200, 1000, 10},
	"claude-sonnet-5-5": {200, 1000, 10},
	"claude-opus-5-6":   {400, 2000, 20},
	"claude-opus-5-5":   {400, 2000, 20},
	"claude-fable-5-2":  {800, 4000, 20},
}

// For short prompts, and for those of more than longPrompt tokens.
var smallPrices = map[string][2]price{"claude-haiku-5-5": {{10, 50, 1}, {50, 250, 5}}}

const longPrompt = 100_000

// Dollars for some requests together as if there were no batches, for a person to read. The limits only count Cost.
func Dollars(name string, used Usage, requests int64) float64 {
	one := prices[name]
	if sizes, small := smallPrices[name]; small {
		one = sizes[0]
		if used.Input+used.Write+used.Read > longPrompt*max(1, requests) {
			one = sizes[1]
		}
	}
	input, output, read := float64(one.input)/100, float64(one.output)/100, float64(one.read)/100
	// Without the conversions, some processors round less often, and the sum would depend on the computer.
	written := float64(float64(used.Write)*1.25) + float64(float64(used.WriteHour)*0.75)
	sum := float64(float64(used.Input)*input) + float64(written*input)
	sum += float64(float64(used.Read) * read)
	return (sum + float64(float64(used.Output)*output)) / 1_000_000
}

// Cost of one request, rounded up. A write into the cache costs 1.25 times the input, or 2 times for an hour, and a batch
// costs half.
func Cost(name string, used Usage, batched bool) (money.Money, error) {
	cost, known := prices[name]
	if sizes, small := smallPrices[name]; small {
		cost, known = sizes[0], true
		if used.Input+used.Write+used.Read > longPrompt {
			cost = sizes[1]
		}
	}
	if !known {
		return 0, fmt.Errorf("no price known for %q", name)
	}
	if min(used.Input, used.Output, used.Write-used.WriteHour, used.WriteHour, used.Read) < 0 {
		return 0, fmt.Errorf("impossible usage: %+v", used)
	}
	// In quarters of a cent per million tokens, so that all of it stays exact.
	sum := 4*(used.Input*cost.input+used.Output*cost.output+used.Read*cost.read) + 5*(used.Write-used.WriteHour)*cost.input +
		8*used.WriteHour*cost.input
	if batched {
		return money.Money(up(sum, 400*batchShare)), nil
	}
	return money.Money(up(sum, 400)), nil
}

const batchShare = 2 // a batch costs the whole price divided by this

// InBatch gives what a batch costs instead of this.
func InBatch(whole money.Money) money.Money { return money.Money(up(int64(whole), batchShare)) }

// up divides and rounds up.
func up(sum, by int64) int64 { return (sum + by - 1) / by }
