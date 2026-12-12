package engine

import (
	"context"
	"time"
)

// MaxBacktestDays reserves four of the provider's 5000 rows for the crossing
// predecessor, open or settling sessions and indicator alignment.
const MaxBacktestDays = 4996

// IndicatorRequest separates the selected result line from provider parameters.
type IndicatorRequest struct {
	Name, Output string
	Params       map[string]any
}

type DailyBar struct {
	InstrumentType string // /time_series meta.type, empty if unknown
	Date           string
	ClosedAt       time.Time
	Close          float64
	Values         map[string]float64
}

type DailyCheck struct {
	Date     string
	ClosedAt time.Time
	Matched  bool
	Values   map[string]any
	// Fields holds the complete set of resolved field operands by path.
	// Nil means no field operands. An empty map means all were missing.
	Fields map[string]float64
	// PreviousDate is the cursor used to evaluate a field check, initially "".
	PreviousDate string
}

type BacktestAlert struct {
	Symbol string
	Date   string
	Values map[string]any
}

// DailySource returns up to days closed sessions plus their immediate predecessor,
// oldest first. Requests and values use operand paths as keys. Only confirmed
// short histories and undefined indicator values may be omitted without error.
type DailySource interface {
	History(ctx context.Context, symbol string, days int, indicators map[string]IndicatorRequest) ([]DailyBar, error)
}
