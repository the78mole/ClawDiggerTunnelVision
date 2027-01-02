// Package money has exact amounts.
package money

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Money in millionths of a dollar. Sums of it are exact.
type Money int64

// Dollar is one dollar.
const Dollar Money = 1_000_000

const digits = 6 // after the point

var amount = regexp.MustCompile(`^([0-9]{1,6})(?:\.([0-9]+))?$`)

// Parse reads dollars such as 2.5. What is smaller than a millionth is left out.
func Parse(text string) (Money, error) {
	parts := amount.FindStringSubmatch(text)
	if parts == nil {
		return 0, errors.New("no amount in dollars")
	}
	fraction := (parts[2] + strings.Repeat("0", digits))[:digits]
	value, err := strconv.ParseInt(parts[1]+fraction, 10, 64)
	return Money(value), err
}

func (m Money) String() string { return fmt.Sprintf("%.2f $", float64(m)/float64(Dollar)) }

// MarshalJSON writes dollars.
func (m Money) MarshalJSON() ([]byte, error) {
	return strconv.AppendFloat(nil, float64(m)/float64(Dollar), 'f', -1, 64), nil
}
