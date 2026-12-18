package notify

import (
	"bytes"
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

func sampleOrder() orders.Order {
	return orders.Order{
		ID:          "6f1c2b9e-0000-4000-8000-000000000001",
		CompanyName: "Café Verde\nLtd",
		ExpiresAt:   time.Date(2026, 12, 19, 10, 4, 0, 0, time.UTC),
		Items:       []orders.Item{{ProductName: "Tomato", Unit: "kg", Quantity: 5000}, {ProductName: "Spinach", Unit: "bunch", Quantity: 2500}},
	}
}

func TestOrderPlacedPostsToTopic(t *testing.T) {
	var mu sync.Mutex
	var gotPath, gotTitle, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotPath, gotTitle, gotBody = r.URL.Path, r.Header.Get("Title"), string(b)
		mu.Unlock()
	}))
	defer srv.Close()

	n := NewNtfy(srv.URL, "easyvege-test-topic", "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	n.OrderPlaced(sampleOrder())
	n.Wait()

	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/easyvege-test-topic" {
		t.Errorf("posted to %q", gotPath)
	}
	// Non-ASCII title is RFC 2047 encoded; the newline in the name is removed.
	if !strings.HasPrefix(gotTitle, "=?utf-8?q?New_order:_Caf") || strings.Contains(gotTitle, "\n") {
		t.Errorf("title = %q", gotTitle)
	}
	for _, want := range []string{"Tomato: 5 kg", "Spinach: 2.5 bunch", "6f1c2b9e", "2026-12-19 10:04 UTC"} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("body %q lacks %q", gotBody, want)
		}
	}
}

func TestOrderPlacedFailureIsOnlyLogged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	var logs bytes.Buffer
	var mu sync.Mutex
	n := NewNtfy(srv.URL, "t", "", slog.New(slog.NewTextHandler(&lockedWriter{w: &logs, mu: &mu}, nil)))
	n.OrderPlaced(sampleOrder()) // must return without error or panic
	n.Wait()

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(logs.String(), "ntfy notification failed") {
		t.Errorf("failure not logged: %s", logs.String())
	}
}

func TestEmptyTopicDisablesNotifications(t *testing.T) {
	n := NewNtfy("https://ntfy.sh", "", "tk_unused", slog.Default())
	if n != nil {
		t.Fatal("expected nil notifier for empty topic")
	}
	n.OrderPlaced(sampleOrder()) // nil receiver is a no-op
	n.Wait()
}

func TestTokenIsSentAsBearerAuth(t *testing.T) {
	for _, tc := range []struct {
		name, token, wantAuth string
	}{
		{"with token", "tk_abc123", "Bearer tk_abc123"},
		{"without token", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var gotAuth string
			var hasAuth bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				_, hasAuth = r.Header["Authorization"]
				gotAuth = r.Header.Get("Authorization")
				mu.Unlock()
			}))
			defer srv.Close()

			n := NewNtfy(srv.URL, "t", tc.token, slog.New(slog.NewTextHandler(io.Discard, nil)))
			n.OrderPlaced(sampleOrder())
			n.Wait()

			mu.Lock()
			defer mu.Unlock()
			if gotAuth != tc.wantAuth || hasAuth != (tc.wantAuth != "") {
				t.Errorf("Authorization = %q (present %v), want %q", gotAuth, hasAuth, tc.wantAuth)
			}
		})
	}
}

func TestRateLimitIsLoggedWithAuthState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "limit reached", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	var logs bytes.Buffer
	var mu sync.Mutex
	n := NewNtfy(srv.URL, "t", "", slog.New(slog.NewTextHandler(&lockedWriter{w: &logs, mu: &mu}, nil)))
	n.OrderPlaced(sampleOrder())
	n.Wait()

	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"429 Too Many Requests", "authenticated=false"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q: %s", want, logs.String())
		}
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
