package engine

import "time"

// ScheduledRule includes the last committed trading date for each daily symbol
// and its field operands, keyed first by symbol and then by operand path.
type ScheduledRule struct {
	Rule
	CreatedAt   time.Time
	DailyDates  map[string]string
	DailyFields map[string]map[string]float64
}

// LiveTick keeps the receipt instant separate from the provider's candle minute.
// ID is stable across intake retries. Gap invalidates the preceding tick pair.
// Revision is the committed rule snapshot at socket read, before queueing.
// Only legacy receipts use zero and fall back to wall-clock membership.
type LiveTick struct {
	ID         string
	Symbol     string
	Price      float64
	ReceivedAt time.Time
	Revision   int64
	Minute     time.Time
	Gap        bool
}
