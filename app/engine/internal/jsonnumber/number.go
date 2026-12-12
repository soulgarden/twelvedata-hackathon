// Package jsonnumber handles numeric literals whose JSON syntax is already validated.
package jsonnumber

import (
	"strconv"
	"strings"
)

// LongThreshold selects normalization before ParseFloat. Its decimal buffer
// holds 800 digits and its exponent reader can stop accumulating early.
const LongThreshold = 800

const (
	exponent     = "e"
	decimalPoint = "."
	signAndZeros = "-0"
	zero         = "0"
	minus        = "-"
)

// Float64 rejects overflow and nonzero values rounded to zero.
func Float64(raw string) (float64, bool) {
	if len(raw) > LongThreshold {
		digits, point, ok := DecimalDigits(raw)
		if !ok {
			return 0, false
		}
		sign := ""
		if raw[0] == '-' {
			sign = minus
		}
		if digits == "" {
			raw = sign + zero
		} else {
			raw = sign + digits[:1] + decimalPoint + digits[1:] + exponent + strconv.Itoa(point-1)
		}
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || value != 0 {
		return value, err == nil
	}
	digits, _, ok := DecimalDigits(raw)
	return value, ok && digits == ""
}

// DecimalDigits locates the decimal point relative to the first nonzero
// digit. For example, 0.0300e3 gives ("3", 2). Never expand an exponent.
func DecimalDigits(raw string) (digits string, point int, ok bool) {
	mantissa, power, hasPower := strings.Cut(strings.ToLower(raw), exponent)
	_, fraction, _ := strings.Cut(mantissa, decimalPoint)
	digits = strings.TrimLeft(strings.ReplaceAll(mantissa, decimalPoint, ""), signAndZeros)
	point = len(digits) - len(fraction)
	if hasPower && digits != "" {
		shift, err := strconv.Atoi(power)
		// Check the full float64 exponent range before adding to avoid
		// integer overflow. ParseFloat handles rounding at the endpoints.
		if err != nil || shift < -323-point || shift > 309-point {
			return "", 0, false
		}
		point += shift
	}
	return strings.TrimRight(digits, zero), point, true
}
