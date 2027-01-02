package model

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
)

// The last version in Python wrote down the cases in testdata. They are fixed examples now and must not change.
//
// @relation(REV-014, scope=function)
func TestCostAsRecorded(t *testing.T) {
	data, err := os.ReadFile("testdata/costs.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Model   string
		Usage   Usage
		Batched bool
		Dollars float64
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) < 40 {
		t.Fatal(err, len(cases))
	}
	for _, one := range cases {
		got, err := Cost(one.Model, one.Usage, one.Batched)
		// Rounded up to a millionth, and never down.
		if more := float64(got) - one.Dollars*1e6; err != nil || more < -1e-6 || more > 1+1e-6 {
			t.Errorf("%+v: %d, %v", one, got, err)
		}
		if whole := Dollars(one.Model, one.Usage, 1); !one.Batched && whole != one.Dollars {
			t.Errorf("%+v: %v dollars", one, whole)
		}
	}
}

// @relation(REV-026, scope=function)
func TestEstimateAsRecorded(t *testing.T) {
	data, err := os.ReadFile("testdata/estimates.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Model   string
		Lines   int
		Earlier [][2]float64
		Dollars float64
		Part    float64
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) < 20 {
		t.Fatal(err, len(cases))
	}
	for _, one := range cases {
		var earlier []Done
		for _, done := range one.Earlier {
			earlier = append(earlier, Done{int(done[0]), money.Money(math.Round(done[1] * 1e6))})
		}
		got, err := Estimate(one.Model, one.Lines, earlier)
		if more := float64(got) - one.Dollars*1e6; err != nil || more < -1 || more > 2 {
			t.Errorf("%+v: %d, %v", one, got, err)
		}
		got, err = EstimatePart(one.Model, one.Lines, earlier)
		if more := float64(got) - one.Part*1e6; err != nil || more < -1 || more > 2 {
			t.Errorf("%+v as a part: %d, %v", one, got, err)
		}
	}
	for _, name := range []string{"claude-next-9", Small[0]} {
		if _, err := Estimate(name, 1, nil); err == nil {
			t.Error("an estimate for", name)
		}
		if _, err := EstimatePart(name, 1, nil); err == nil {
			t.Error("an estimate for a part with", name)
		}
	}
}

// @relation(REV-109, scope=function)
func TestCost(t *testing.T) {
	for _, name := range slices.Concat(Names, Small) { // without a price, a model has no effect on the limits
		if got, err := Cost(name, Usage{Input: 1}, true); got < 1 || got > 5 || err != nil {
			t.Error(name, got, err)
		}
	}
	for _, used := range []Usage{{Input: -1}, {Output: -1}, {Read: -1}, {Write: 1, WriteHour: 2}, {WriteHour: -1}} {
		if _, err := Cost(Names[0], used, false); err == nil {
			t.Errorf("%+v has a price", used)
		}
	}
	if _, err := Cost("claude-next-9", Usage{}, false); err == nil {
		t.Error("an unknown model has a price")
	}
}
