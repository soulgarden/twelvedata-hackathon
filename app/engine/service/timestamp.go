package service

import (
	"regexp"
	"strings"
	"time"
)

const (
	utcSuffix         = "Z"
	utcSecondLayout   = "2006-01-02T15:04:05"
	dateTimeSeparator = "T"
	fractionSeparator = "."
	zeroDigit         = "0"
	millisPadding     = "000"
	microsPadding     = "000000"
	timestampSyntax   = `^([0-9]{4}-[0-9]{2}-[0-9]{2})[Tt]([0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]+))?([Zz]|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])$`
)

// time.Parse accepts some invalid offsets and truncates sub-nanosecond
// precision. Parse the calendar and offset separately from the decimal.
var timestampPattern = regexp.MustCompile(timestampSyntax)

type timestamp struct {
	second   time.Time
	fraction string // decimal digits without trailing zeros
}

func parseTimestamp(text string) (timestamp, bool) {
	parts := timestampPattern.FindStringSubmatch(text)
	if parts == nil {
		return timestamp{}, false
	}
	second, err := time.Parse(time.RFC3339, parts[1]+dateTimeSeparator+parts[2]+strings.ToUpper(parts[4]))
	second = second.UTC()
	if err != nil || second.Year() < 0 || second.Year() > 9999 {
		return timestamp{}, false
	}
	return timestamp{second, strings.TrimRight(parts[3], zeroDigit)}, true
}

func (ts timestamp) String() string {
	prefix := ts.second.Format(utcSecondLayout)
	f := ts.fraction
	switch {
	case f == "":
		return prefix + utcSuffix
	case len(f) < 3:
		f += millisPadding[len(f):]
	case len(f) > 3 && len(f) < 6:
		f += microsPadding[len(f):]
	}
	return prefix + fractionSeparator + f + utcSuffix
}

// Detections are stored at microsecond precision. Rounding down the
// inclusive lower bound would include a detection before the requested time.
func (ts timestamp) ceilMicrosecond() time.Time {
	us := 0
	for i := range 6 {
		us *= 10
		if i < len(ts.fraction) {
			us += int(ts.fraction[i] - '0')
		}
	}
	if len(ts.fraction) > 6 {
		us++
	}
	return ts.second.Add(time.Duration(us) * time.Microsecond)
}
