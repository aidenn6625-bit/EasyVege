package inventory

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/easyvege/backend/internal/testdb"
)

func TestParseAndFormatQty(t *testing.T) {
	cases := []struct {
		in   string
		want Qty
		str  string
	}{
		{"12", 12000, "12"},
		{"2.5", 2500, "2.5"},
		{"0.125", 125, "0.125"},
		{"1e2", 100000, "100"},
		{"-3.10", -3100, "-3.1"},
		{"999999999.999", MaxQty, "999999999.999"},
	}
	for _, c := range cases {
		got, err := ParseQty(c.in)
		if err != nil || got != c.want || got.String() != c.str {
			t.Errorf("ParseQty(%q) = %d (%s), %v; want %d (%s)", c.in, got, got, err, c.want, c.str)
		}
	}
	for _, bad := range []string{"", "abc", "1.2345", "1000000000", "NaN"} {
		if _, err := ParseQty(bad); err == nil {
			t.Errorf("ParseQty(%q) accepted", bad)
		}
	}
}

func TestQtyJSON(t *testing.T) {
	var v struct{ Q Qty }
	if err := json.Unmarshal([]byte(`{"Q": 2.75}`), &v); err != nil || v.Q != 2750 {
		t.Fatalf("unmarshal number: %d, %v", v.Q, err)
	}
	if err := json.Unmarshal([]byte(`{"Q": "2.75"}`), &v); err == nil {
		t.Error("a JSON string was accepted as a quantity")
	}
	out, _ := json.Marshal(struct{ Q Qty }{2750})
	if string(out) != `{"Q":2.75}` {
		t.Errorf("marshal = %s", out)
	}
}

// TestQtyNumericRoundTrip checks the pgx NUMERIC encode/decode against a real server.
func TestQtyNumericRoundTrip(t *testing.T) {
	pool := testdb.New(t, "inventory")
	for _, q := range []Qty{0, 1, 2500, 12000, -3100, MaxQty} {
		var back Qty
		var text string
		if err := pool.QueryRow(context.Background(), `SELECT $1::numeric(12,3), $1::numeric(12,3)::text`, q).Scan(&back, &text); err != nil {
			t.Fatalf("round trip %s: %v", q, err)
		}
		if back != q {
			t.Errorf("round trip %s came back as %s (postgres saw %s)", q, back, text)
		}
	}
	// Scanning a value with more than 3 decimals must fail, not round silently.
	var q Qty
	if err := pool.QueryRow(context.Background(), `SELECT 1.2345::numeric`).Scan(&q); err == nil {
		t.Errorf("scanned 1.2345 as %s without error", q)
	}
}
