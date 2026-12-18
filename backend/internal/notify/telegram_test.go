package notify

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/easyvege/backend/internal/orders"
)

const testToken = "123456:SECRET-test-token"

func sampleOrder() orders.Order {
	return orders.Order{
		ID:          "6f1c2b9e-0000-4000-8000-000000000001",
		CompanyName: "Café Verde\nLtd",
		ExpiresAt:   time.Date(2026, 12, 19, 10, 4, 0, 0, time.UTC),
		Items:       []orders.Item{{ProductName: "Tomato", Unit: "kg", Quantity: 5000}, {ProductName: "Spinach", Unit: "bunch", Quantity: 2500}},
	}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestOrderPlacedSendsMessage(t *testing.T) {
	var mu sync.Mutex
	var gotPath, gotType string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotPath, gotType = r.URL.Path, r.Header.Get("Content-Type")
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer srv.Close()

	tg := NewTelegram(srv.URL, testToken, "987654321", quiet())
	tg.OrderPlaced(sampleOrder())
	tg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/bot"+testToken+"/sendMessage" {
		t.Errorf("posted to %q", gotPath)
	}
	if gotType != "application/json" {
		t.Errorf("Content-Type = %q", gotType)
	}
	if got["chat_id"] != "987654321" {
		t.Errorf("chat_id = %v", got["chat_id"])
	}
	if _, ok := got["parse_mode"]; ok {
		t.Error("parse_mode must not be set: company names are untrusted input")
	}
	text, _ := got["text"].(string)
	// The newline in the company name is flattened so the title stays one line.
	for _, want := range []string{"New order: Café Verde Ltd\n", "Tomato: 5 kg", "Spinach: 2.5 bunch", "6f1c2b9e", "2026-12-19 10:04 UTC"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q lacks %q", text, want)
		}
	}
}

func TestFailureIsLoggedWithoutToken(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{"api error", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
		}, "chat not found"},
		{"unreachable", nil, "telegram sendMessage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := "http://127.0.0.1:1" // nothing listens here
			if tc.handler != nil {
				srv := httptest.NewServer(tc.handler)
				defer srv.Close()
				url = srv.URL
			}
			var logs bytes.Buffer
			var mu sync.Mutex
			tg := NewTelegram(url, testToken, "1", slog.New(slog.NewTextHandler(&lockedWriter{w: &logs, mu: &mu}, nil)))
			tg.OrderPlaced(sampleOrder()) // must return without error or panic
			tg.Wait()

			mu.Lock()
			defer mu.Unlock()
			out := logs.String()
			if !strings.Contains(out, "telegram notification failed") || !strings.Contains(out, tc.want) {
				t.Errorf("log lacks failure or %q: %s", tc.want, out)
			}
			if strings.Contains(out, "SECRET") {
				t.Errorf("bot token leaked into the log: %s", out)
			}
		})
	}
}

func TestMissingSettingsDisableAlerts(t *testing.T) {
	for _, c := range [][2]string{{"", "1"}, {testToken, ""}, {"", ""}} {
		tg := NewTelegram(TelegramAPI, c[0], c[1], quiet())
		if tg != nil {
			t.Fatalf("NewTelegram(%q, %q) should be nil", c[0], c[1])
		}
		tg.OrderPlaced(sampleOrder()) // nil receiver is a no-op
		tg.Wait()
	}
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
