package jsonnumber

import (
	"math"
	"strings"
	"testing"
)

func TestFloat64(t *testing.T) {
	zeros := strings.Repeat("0", 99999)
	largePower := strings.Repeat("9", LongThreshold+1)
	for _, tc := range []struct {
		raw   string
		want  float64
		valid bool
	}{
		{"-1.25", -1.25, true},
		{"0." + strings.Repeat("0", 9999) + "1e100000", 0, false},
		{"0." + zeros + "1e100000", 1, true},
		{"-0." + zeros + "125E+100000", -1.25, true},
		{"1" + zeros + "0e-100000", 1, true},
		{"1e" + largePower, 0, false},
		{"1e-" + largePower, 0, false},
		{"-0.00e" + largePower, math.Copysign(0, -1), true},
		{"5." + zeros + "e-324", math.SmallestNonzeroFloat64, true},
		{"1." + zeros + "e-324", 0, false},
		{"1.7976931348623157" + zeros + "e308", math.MaxFloat64, true},
		{"1.8" + zeros + "e308", 0, false},
	} {
		got, valid := Float64(tc.raw)
		if valid != tc.valid || valid && math.Float64bits(got) != math.Float64bits(tc.want) {
			t.Errorf("Float64(%.32s..., %d bytes) = (%v, %v), want (%v, %v)", tc.raw, len(tc.raw), got, valid, tc.want, tc.valid)
		}
	}
}
