package engine

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestParseField(t *testing.T) {
	r, ok := ParseField("New_endpoint2.rows.1.Line-item. Revenue (USD) ")
	if !ok || !r.Valid() || r.Endpoint != "New_endpoint2" ||
		!slices.Equal(r.Segments, []string{"rows", "1", "Line-item", " Revenue (USD) "}) {
		t.Fatalf("unexpected field request %+v, ok=%t", r, ok)
	}
	for _, path := range []string{
		"", "e", ".x", "e.", "e..x", "e.x.", "e. ", "e.\t\u00a0.x",
		"e.rows.+1.X", "e.rows.-1.X", "e.rows.-0", "e.rows.01.X", "e.00",
		"_e.x", "0e.x", "e-x.y", " e.x", "e .x", "é.x", "e\n.x",
		"/e.x", "../e.x", "e/other.x", "https://example.com/e.x", "e?symbol=A.x",
		"e#fragment.x", "e%2Fother.x", "e\\other.x", "e&apikey=test.x",
	} {
		if got, ok := ParseField(path); ok {
			t.Errorf("accepted %q as %+v", path, got)
		}
	}
}

func TestFieldRequestValidation(t *testing.T) {
	for _, endpoint := range []string{
		"api_usage", "API_USAGE", "BaTcH", "COMPLEX", "Usage", "api_Credits", "credits",
		"ACCOUNT", "api_key", "apikey", "api_keys", "batch_requests", "complex_data",
		"e.x", "e?symbol=Z", "e/other", "",
	} {
		r := FieldRequest{Endpoint: endpoint, Segments: []string{"x"}}
		if r.Valid() {
			t.Errorf("accepted endpoint %q", endpoint)
		}
		if _, ok := r.Resolve(map[string]any{"x": json.Number("1")}); ok {
			t.Errorf("resolved invalid request %+v", r)
		}
		if !strings.Contains(endpoint, ".") {
			if _, ok := ParseField(endpoint + ".x"); ok {
				t.Errorf("parsed forbidden endpoint %q", endpoint)
			}
		}
	}
	for _, segments := range [][]string{nil, {}, {""}, {"a.b"}, {"rows", "01"}, {"-1"}, {" "}} {
		if (FieldRequest{Endpoint: "e", Segments: segments}).Valid() {
			t.Errorf("accepted segments %q", segments)
		}
	}
}

func fieldDocument(t *testing.T, raw string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var document any
	if err := d.Decode(&document); err != nil {
		t.Fatal(err)
	}
	return document
}

func checkField(t *testing.T, document any, path string, want float64, present bool) {
	t.Helper()
	r, ok := ParseField(path)
	if !ok {
		t.Fatalf("rejected valid path %q", path)
	}
	got, ok := r.Resolve(document)
	if ok != present || got != want {
		t.Errorf("%s = (%v, %t), want (%v, %t)", path, got, ok, want, present)
	}
}

func TestResolveFieldPaths(t *testing.T) {
	// FLD-01: selected latest reports from the public AAPL and MSFT fixtures.
	aapl := fieldDocument(t, `{"earnings":[{"eps_estimate":1.98,"eps_actual":2.1,"surprise_prc":6.06}]}`)
	msft := fieldDocument(t, `{"earnings":[{"surprise_prc":3.6}]}`)
	checkField(t, aapl, "earnings.earnings.0.surprise_prc", 6.06, true)
	checkField(t, msft, "earnings.earnings.0.surprise_prc", 3.6, true)
	checkField(t, aapl, "earnings.earnings.0.eps_actual", 2.1, true)
	checkField(t, aapl, "earnings.earnings.0.eps_estimate", 1.98, true)

	income := fieldDocument(t, `{"income_statement":[{"sales":120},{"sales":90}]}`)
	checkField(t, income, "income_statement.income_statement.0.sales", 120, true)
	checkField(t, income, "income_statement.income_statement.1.sales", 90, true)
	other := fieldDocument(t, `{"rows":[{"X":"12","x":"1"},{"Line-item":{"Revenue (USD)":110," X ":4}}]}`)
	checkField(t, other, "new_endpoint.rows.1.Line-item.Revenue (USD)", 110, true)
	checkField(t, other, "new_endpoint.rows.1.Line-item. X ", 4, true)
	checkField(t, other, "e.rows.0.X", 12, true)
	checkField(t, other, "e.rows.0.x", 1, true)
	checkField(t, fieldDocument(t, `[[0]]`), "e.0.0", 0, true)
}

func TestResolveMissingField(t *testing.T) {
	doc := fieldDocument(t, `{"earnings":[],"rows":[{"X":2}],"0":3,"a.b":3}`)
	for _, path := range []string{
		"e.earnings.0", "e.parent.x", "e.rows.0.Y", "e.rows.0.X.y", "e.rows.1.X",
		"e.rows.18446744073709551616.X", "e.rows.X", "e.0", "e.a.b", "e.rows.0", "e.rows",
	} {
		checkField(t, doc, path, 0, false)
	}
}

func TestResolveFieldNumbers(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want float64
	}{
		{"0", 0}, {`"0"`, 0}, {`"-1.20"`, -1.2}, {`" 12 "`, 12},
		{`"\t -1.2e+2 \u00a0"`, -120}, {"5E-324", math.SmallestNonzeroFloat64},
		{"1.7976931348623157e308", math.MaxFloat64},
		{"0." + strings.Repeat("0", 99999) + "1e100000", 1},
	} {
		checkField(t, fieldDocument(t, "["+tc.raw+"]"), "e.0", tc.want, true)
	}
	for _, raw := range []string{
		"null", "true", "false", "{}", "[]", `""`, `" "`, `"text"`, `"12 USD"`, `"12%"`,
		`"+1"`, `"01"`, `"-01"`, `".2"`, `"1."`, `"1e"`, `"NaN"`, `"Infinity"`, `"0x10"`,
		`"1_000"`, `"1e400"`, "1e400", `"1e-400"`, "1e-400",
	} {
		t.Run(raw, func(t *testing.T) {
			checkField(t, fieldDocument(t, "["+raw+"]"), "e.0", 0, false)
		})
	}
}

func TestResolveOverflowPreservesNeighbors(t *testing.T) {
	for _, raw := range []string{`{"x":0,"bad":1e400,"y":"2"}`, `{"y":"2","bad":1e400,"x":0}`} {
		doc := fieldDocument(t, raw)
		checkField(t, doc, "e.bad", 0, false)
		checkField(t, doc, "e.x", 0, true)
		checkField(t, doc, "e.y", 2, true)
	}
}
