package repository

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	fieldNow      = "2026-12-11T21:20:00Z"
	surpriseField = "earnings.earnings.0.surprise_prc"
	noReports     = `{"code":404,"status":"error","message":"No earnings data available for this symbol."}`
)

func field(t *testing.T, path string) engine.FieldRequest {
	t.Helper()
	r, ok := engine.ParseField(path)
	if !ok {
		t.Fatalf("invalid test field %s", path)
	}
	return r
}

func readFields(t *testing.T, d *Daily, symbol string, requests map[string]engine.FieldRequest, want map[string]float64) {
	t.Helper()
	got, err := d.Fields(t.Context(), symbol, requests)
	if err != nil || got == nil || !maps.Equal(got, want) {
		t.Fatalf("Fields = %v, %v, want %v", got, err, want)
	}
	clear(got) // each user owns their result
}

func TestFieldsShareDocumentsAcrossRules(t *testing.T) {
	f := newFixture(t, fieldNow)
	f.provider.set("earnings", `{"meta":{"symbol":"AAPL","exchange":"NASDAQ"},"earnings":[
		{"date":"2026-11-02","eps_estimate":1.98,"eps_actual":2.1,"surprise_prc":6.06},
		{"date":"2026-07-30","surprise_prc":6.88}],"status":"ok"}`)
	f.provider.set("statistics", `{"meta":{"symbol":"AAPL"},"statistics":{"valuations_metrics":{"trailing_pe":95}}}`)
	f.provider.set("income_statement", `{"income_statement":[{"sales":120},{"sales":"90"}]}`)
	f.provider.set("New_endpoint2", `{"rows":[{},{"Line-item":{"Revenue (USD)":110,"?format=CSV&symbol=X":9}}]}`)

	first := map[string]engine.FieldRequest{
		pathLeft:  field(t, "earnings.earnings.0.eps_actual"),
		pathRight: field(t, "earnings.earnings.0.eps_estimate"),
		"other":   field(t, surpriseField),
		"older":   field(t, "earnings.earnings.1.surprise_prc"),
		"ratio":   field(t, "statistics.valuations_metrics.trailing_pe"),
		"sales":   field(t, "income_statement.income_statement.1.sales"),
		"revenue": field(t, "New_endpoint2.rows.1.Line-item.Revenue (USD)"),
		"local":   field(t, "New_endpoint2.rows.1.Line-item.?format=CSV&symbol=X"),
	}
	readFields(t, f.daily, "AAPL", first, map[string]float64{
		pathLeft: 2.1, pathRight: 1.98, "other": 6.06, "older": 6.88, "ratio": 95, "sales": 90, "revenue": 110, "local": 9,
	})
	// A second user's paths select different parts of the same documents.
	second := map[string]engine.FieldRequest{
		pathLeft:  field(t, "income_statement.income_statement.0.sales"),
		pathRight: field(t, "statistics.statistics.valuations_metrics.trailing_pe"),
		"missing": field(t, "earnings.earnings.2.surprise_prc"),
	}
	readFields(t, f.daily, "AAPL", second, map[string]float64{pathLeft: 120, pathRight: 95})
	for _, endpoint := range []string{"earnings", "statistics", "income_statement", "New_endpoint2"} {
		if got := f.provider.query(endpoint).Encode(); got != "format=JSON&symbol=AAPL" || f.provider.hit(endpoint) != 1 {
			t.Errorf("%s query %q, hits %d", endpoint, got, f.provider.hit(endpoint))
		}
	}
	f.provider.set("earnings", `{"earnings":[{"surprise_prc":3.6}]}`)
	f.provider.set("statistics", `{"valuations_metrics":{"trailing_pe":"25.4"}}`)
	readFields(t, f.daily, "MSFT", map[string]engine.FieldRequest{
		pathLeft: first["other"], pathRight: first["ratio"],
	}, map[string]float64{pathLeft: 3.6, pathRight: 25.4})
	readFields(t, f.daily, "AAPL", map[string]engine.FieldRequest{pathRight: first["other"]}, map[string]float64{pathRight: 6.06})
	if takes, _ := f.budget.counts(); takes != 6 || f.provider.total() != 6 {
		t.Errorf("credits %d, calls %d, want 6 each", takes, f.provider.total())
	}
}

func TestFieldsUseNumberAndPreserveNeighbors(t *testing.T) {
	f := newFixture(t, fieldNow)
	// values, datetime and meta.interval have deliberately non-candle shapes.
	f.provider.set("e", `{"meta":{"interval":5},"datetime":3,"values":[0,1e400,"2"," -1.2e+2 ",null,true,"12 USD","01","1e400"],"0":3,"a.b":3}`)
	f.provider.set("other", `[{"X":"12","x":"1"}]`)
	requests := map[string]engine.FieldRequest{}
	for _, path := range []string{"e.values.0", "e.values.1", "e.values.2", "e.values.3", "e.values.4", "e.values.5", "e.values.6",
		"e.values.7", "e.values.8", "e.values.9", "e.0", "e.a.b", "e.missing.y", "other.0.X", "other.0.x", "other.0.Y"} {
		requests[path] = field(t, path)
	}
	readFields(t, f.daily, "BTC/USD", requests, map[string]float64{
		"e.values.0": 0, "e.values.2": 2, "e.values.3": -120, "other.0.X": 12, "other.0.x": 1,
	})
	if got := f.provider.query("e").Encode(); got != "format=JSON&symbol=BTC%2FUSD" {
		t.Fatalf("unexpected symbol encoding %q", got)
	}
}

func TestFieldsPreflight(t *testing.T) {
	f := newFixture(t, fieldNow)
	good := field(t, surpriseField)
	invalid := func(symbol string, bad engine.FieldRequest) {
		t.Helper()
		got, err := f.daily.Fields(t.Context(), symbol, map[string]engine.FieldRequest{pathLeft: good, pathRight: bad})
		if got != nil || !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("unexpected preflight result %v, %v", got, err)
		}
		checkErrorText(t, err, f.provider.server.URL)
	}
	for _, endpoint := range []string{"", "a.b", "..", "/a", "\\a", "a%2fb", "https://invalid", "a?apikey=" + testKey, "a#b", "a&format=CSV",
		"API_USAGE", "Api_KeY", "api_CreDits", "Batch", "Batch_Requests", "COMPLEX", "complex_data", "account"} {
		invalid("AAPL", engine.FieldRequest{Endpoint: endpoint, Segments: []string{"x"}})
	}
	for _, segments := range [][]string{nil, {""}, {"a.b"}, {" "}, {"rows", "01"}, {"-1"}} {
		invalid("AAPL", engine.FieldRequest{Endpoint: "e", Segments: segments})
	}
	for _, symbol := range []string{"", "A B", "A\n", strings.Repeat("x", 65), "EVAL:t", "eval:t", "A,B", "A;B",
		"A&symbol=B", "A%26symbol%3dB", "A?format=CSV", "https://invalid", "A#x"} {
		invalid(symbol, good)
	}
	for _, base := range []string{"file:///path", "/root", "http://", f.provider.server.URL + "?apikey=" + testKey, f.provider.server.URL + "#fragment"} {
		f.daily.baseURL = base
		invalid("AAPL", good)
	}
	if takes, _ := f.budget.counts(); takes != 0 || f.provider.total() != 0 {
		t.Fatalf("preflight spent %d credits and %d calls", takes, f.provider.total())
	}
}

func TestFieldsConfirmedAbsence(t *testing.T) {
	for _, tc := range []reply{
		{200, `{"earnings":[]}`},
		{200, `{"meta":{"symbol":"aapl"},"status":"ok","earnings":[{"eps_actual":null}]}`},
		{404, noReports},
	} {
		f := newFixture(t, fieldNow)
		f.provider.setStatus("earnings", tc.status, tc.body)
		requests := map[string]engine.FieldRequest{pathLeft: field(t, surpriseField), pathRight: field(t, "earnings.code")}
		readFields(t, f.daily, "AAPL", requests, map[string]float64{})
		f.provider.set("earnings", `{"earnings":[{"surprise_prc":9}]}`)
		readFields(t, f.daily, "AAPL", requests, map[string]float64{})
		if f.provider.total() != 1 {
			t.Fatal("confirmed absence was not cached")
		}
	}
}

func TestFieldsFailuresDoNotConfirmAbsence(t *testing.T) {
	for name, tc := range map[string]reply{
		"generic 404":               {404, `{"code":404,"message":"not found","status":"error"}`},
		"bad request":               {400, `{"code":400,"status":"error","message":"` + testKey + ` symbol=AAPL"}`},
		"conflicting 500":           {500, noReports},
		"200 error":                 {200, noReports},
		"ambiguous text":            {404, `{"code":404,"status":"error","message":"No earnings data available for this symbol. Access denied."}`},
		"wrong identity in absence": {404, `{"code":404,"status":"error","symbol":"MSFT","message":"No reports for this symbol."}`},
		"contradiction":             {404, `{"code":404,"status":"error","message":"No reports for this symbol","earnings":[]}`},
		"access denied":             {200, `{"message":"access denied","earnings":[]}`},
		"error member":              {200, `{"error":"` + testKey + `","earnings":[]}`},
		"unknown status":            {200, `{"status":"failed","earnings":[]}`},
		"wrong metadata":            {200, `{"meta":{"symbol":"MSFT"},"earnings":[]}`},
		"wrong symbol":              {200, `{"symbol":"MSFT","meta":{"symbol":"AAPL"},"earnings":[]}`},
		"malformed":                 {200, `{"earnings":[`},
		"trailing JSON":             {200, `{"earnings":[]} {}`},
		"duplicate":                 {200, `{"earnings":[{"x":1,"\u0078":2}]}`},
		"empty":                     {200, `{}`},
		"only metadata":             {200, `{"status":"ok","meta":{"symbol":"AAPL"}}`},
		"wrong endpoint":            {200, `{"statistics":{}}`},
		"null collection":           {200, `{"earnings":null}`},
		"bad report":                {200, `{"earnings":[42]}`},
		"partial content":           {206, `{"earnings":[]}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, fieldNow)
			f.provider.set("a", `{"x":2}`)
			f.provider.setStatus("earnings", tc.status, tc.body)
			requests := map[string]engine.FieldRequest{pathLeft: field(t, "a.x"), pathRight: field(t, surpriseField)}
			got, err := f.daily.Fields(t.Context(), "AAPL", requests)
			if got != nil || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("unexpected partial result %v, %v", got, err)
			}
			checkErrorText(t, err, f.provider.server.URL)
			f.provider.set("earnings", `{"earnings":[{"surprise_prc":1}]}`)
			readFields(t, f.daily, "AAPL", requests, map[string]float64{pathLeft: 2, pathRight: 1})
			if f.provider.hit("earnings") != 2 || f.provider.hit("a") != 1 {
				t.Fatal("expected only the failed document to reload")
			}
		})
	}
}

func TestFieldsShareAccessState(t *testing.T) {
	for _, tc := range []reply{
		{401, "unreadable"}, {200, rejectedBody},
		{403, rejectedBody}, {200, `{"status":"error","code":403,"message":"` + testKey + `"}`},
	} {
		f := newFixture(t, fieldNow)
		f.provider.setStatus("earnings", tc.status, tc.body)
		requests := map[string]engine.FieldRequest{pathLeft: field(t, surpriseField)}
		for range 2 {
			got, err := f.daily.Fields(t.Context(), "AAPL", requests)
			if got != nil || !errors.Is(err, ErrRejected) || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("denial: %v, %v", got, err)
			}
			checkErrorText(t, err, f.provider.server.URL)
			requests[pathRight] = field(t, "a.x")
		}
		if takes, _ := f.budget.counts(); takes != 1 {
			t.Fatalf("preflight took %d credits", takes)
		}
		f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
		f.clock.Set(f.clock.Now().Add(15 * time.Minute))
		_, err := f.daily.History(t.Context(), "AAPL", 3, nil)
		if tc.status == 401 || tc.status == 200 && tc.body == rejectedBody {
			if !errors.Is(err, ErrRejected) || f.provider.total() != 1 {
				t.Fatalf("rejected key was retried: %v", err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			f.provider.set("earnings", `{"earnings":[]}`)
			delete(requests, pathRight)
			readFields(t, f.daily, "AAPL", requests, map[string]float64{})
		}
	}
}

func TestFieldsStatisticsRejectsWrongPayloadsAndNestedFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"wrong endpoint":                    {`{"earnings":[]}`, ErrInconsistent},
		"wrong wrapped endpoint":            {`{"statistics":{"earnings":[]}}`, ErrInconsistent},
		"invalid group":                     {`{"valuations_metrics":[]}`, ErrInconsistent},
		"wrong symbol":                      {`{"statistics":{"symbol":"MSFT","valuations_metrics":{"trailing_pe":55}}}`, ErrInconsistent},
		"wrong inner meta":                  {`{"meta":{"symbol":"AAPL"},"statistics":{"meta":{"symbol":"MSFT"},"valuations_metrics":{"trailing_pe":55}}}`, ErrInconsistent},
		"inner rejection":                   {`{"statistics":{"status":"error","code":429}}`, ErrRateLimited},
		"inner error despite outer success": {`{"status":"ok","statistics":{"status":"error","code":500,"valuations_metrics":{"trailing_pe":55}}}`, ErrUnavailable},
		"empty wrapper":                     {`{"statistics":{}}`, ErrInconsistent},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, fieldNow)
			f.provider.set("statistics", tc.body)
			requests := map[string]engine.FieldRequest{
				pathLeft:  field(t, "statistics.valuations_metrics.trailing_pe"),
				pathRight: field(t, "statistics.statistics.valuations_metrics.trailing_pe"),
			}
			got, err := f.daily.Fields(t.Context(), "AAPL", requests)
			if got != nil || !errors.Is(err, tc.want) {
				t.Fatalf("got %v, %v, want %v", got, err, tc.want)
			}
			checkErrorText(t, err, f.provider.server.URL)
			wantBlocks := 0
			if tc.want == ErrRateLimited {
				wantBlocks = 1
			}
			if takes, blocks := f.budget.counts(); takes != 1 || blocks != wantBlocks {
				t.Fatalf("takes %d, blocks %d, want 1 and %d", takes, blocks, wantBlocks)
			}
			f.clock.Set(f.clock.Now().Add(time.Minute))
			f.provider.set("statistics", `{"meta":{"symbol":"AAPL"},"statistics":{"symbol":"AAPL","valuations_metrics":{"trailing_pe":21}}}`)
			readFields(t, f.daily, "AAPL", requests, map[string]float64{pathLeft: 21, pathRight: 21})
			if f.provider.total() != 2 {
				t.Fatal("bad statistics document was cached")
			}
		})
	}
}
