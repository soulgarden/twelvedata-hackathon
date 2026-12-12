package engine

import "time"

// ScheduledRule includes the last committed trading date for each daily symbol.
type ScheduledRule struct {
	Rule
	CreatedAt  time.Time
	DailyDates map[string]string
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
