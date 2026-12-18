package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/easyvege/backend/internal/demo"
)

func TestDemoEndpointsWhenOff(t *testing.T) {
	e := newEnv(t)
	status, out := e.do("GET", "/api/demo", nil)
	if status != http.StatusOK || strings.TrimSpace(string(out)) != `{"enabled":false}` {
		t.Errorf("GET /api/demo = %d %s", status, out)
	}
	if status, out := e.do("POST", "/api/admin/demo/reset", nil); status != http.StatusNotFound {
		t.Errorf("POST /api/admin/demo/reset = %d %s, want 404", status, out)
	}
}

func TestDemoEndpointsWhenOn(t *testing.T) {
	e := newEnv(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(NewHandler(e.pool, nil, nil, quiet, WithDemo(demo.New(e.pool, 24*time.Hour))))
	defer srv.Close()
	e.srv = srv

	status, out := e.do("POST", "/api/admin/demo/reset", nil)
	if status != http.StatusOK {
		t.Fatalf("reset = %d %s", status, out)
	}
	st := decode[demo.Status](t, out)
	if !st.Enabled || st.LastResetAt == nil || st.NextResetAt == nil || !st.NextResetAt.After(time.Now()) {
		t.Errorf("status after reset = %+v", st)
	}

	// The sample catalogue is visible through the normal API.
	status, out = e.do("GET", "/api/products", nil)
	if status != http.StatusOK || !strings.Contains(string(out), `"Tomato"`) || !strings.Contains(string(out), `"Cabbage"`) {
		t.Errorf("products after reset = %d %s", status, out)
	}

	// A second reset within a minute is refused.
	if status, out := e.do("POST", "/api/admin/demo/reset", nil); status != http.StatusTooManyRequests {
		t.Errorf("second reset = %d %s, want 429", status, out)
	}
}
