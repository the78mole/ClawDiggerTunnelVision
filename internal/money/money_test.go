package money

import "testing"

func TestParse(t *testing.T) {
	for text, want := range map[string]Money{"1": Dollar, "2.5": 2_500_000, "0.000001": 1, "0.0000019": 1, "999999.999999": 999_999_999_999, "007": 7 * Dollar} {
		if got, err := Parse(text); got != want || err != nil {
			t.Error(text, int64(got), err)
		}
	}
	for _, text := range []string{"", ".5", "1.", "-1", "+1", "1e3", "1,5", "1000000", " 1", "1 ", "٣", "0x1"} {
		if got, err := Parse(text); err == nil {
			t.Errorf("%q is %d", text, got)
		}
	}
}
