// Package notify sends new-order alerts to the shop owner through a Telegram
// bot: one HTTPS POST to the Bot API's sendMessage method per order.
//
// Telegram rate-limits per bot, not per IP address, so it works from hosts
// whose outgoing IPs are shared with other apps (such as Render's free tier).
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/easyvege/backend/internal/orders"
)

// TelegramAPI is the public Bot API server.
const TelegramAPI = "https://api.telegram.org"

// Telegram posts order alerts asynchronously to one chat.
type Telegram struct {
	endpoint string // <api>/bot<token>/sendMessage: contains the secret token, never log it
	chatID   string
	client   *http.Client
	log      *slog.Logger
	wg       sync.WaitGroup
}

// NewTelegram returns a notifier that sends to chatID with the bot token, or
// nil if either is empty. A nil *Telegram is safe to use and does nothing.
func NewTelegram(apiBase, botToken, chatID string, log *slog.Logger) *Telegram {
	if botToken == "" || chatID == "" {
		return nil
	}
	return &Telegram{
		endpoint: strings.TrimRight(apiBase, "/") + "/bot" + botToken + "/sendMessage",
		chatID:   chatID,
		client:   &http.Client{Timeout: 10 * time.Second},
		log:      log,
	}
}

// OrderPlaced alerts the owner about a new order. It returns immediately:
// the HTTP call runs in its own goroutine with its own timeout, so a slow or
// failing Telegram never delays or fails the customer's (already committed)
// order. Failures are only logged.
func (t *Telegram) OrderPlaced(o orders.Order) {
	if t == nil {
		return
	}
	text := orderMessage(o)
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := t.send(ctx, text); err != nil {
			t.log.Warn("telegram notification failed; the order itself is saved", "order_id", o.ID, "err", err)
		}
	}()
}

// Wait blocks until in-flight notifications finish (used on shutdown).
func (t *Telegram) Wait() {
	if t != nil {
		t.wg.Wait()
	}
}

// apiResponse is the Bot API's reply envelope.
type apiResponse struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
}

func (t *Telegram) send(ctx context.Context, text string) error {
	// Plain text (no parse_mode): company names are customer input and must
	// not be interpreted as Markdown or HTML.
	body, err := json.Marshal(map[string]any{
		"chat_id":                  t.chatID,
		"text":                     text,
		"disable_web_page_preview": true,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return redact(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return redact(err) // the error text would otherwise contain the URL, and so the token
	}
	defer resp.Body.Close()

	var out apiResponse
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
	if resp.StatusCode != http.StatusOK || !out.OK {
		// e.g. "400 Bad Request: chat not found", "401 Unauthorized: Unauthorized"
		return fmt.Errorf("telegram returned %s: %s", resp.Status, out.Description)
	}
	return nil
}

// redact replaces the request URL in transport errors, which embeds the bot token.
func redact(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s telegram sendMessage: %w", ue.Op, ue.Err)
	}
	return err
}

// orderMessage builds the alert text, e.g.
//
//	🛒 New order: Green Leaf Cafe
//	Tomato: 5 kg
//	Spinach: 3 bunch
//	Order 6f1c... · hold expires 2026-12-19 10:04 UTC
func orderMessage(o orders.Order) string {
	// Keep the company name on the title line, whatever the customer typed.
	company := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, o.CompanyName)

	var b strings.Builder
	fmt.Fprintf(&b, "🛒 New order: %s\n", company)
	for _, it := range o.Items {
		fmt.Fprintf(&b, "%s: %s %s\n", it.ProductName, it.Quantity, it.Unit)
	}
	fmt.Fprintf(&b, "Order %s · hold expires %s", o.ID, o.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"))
	return b.String()
}
