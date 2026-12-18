// Package notify sends new-order push notifications to the admin via ntfy
// (https://ntfy.sh): a plain HTTP POST of a text message to a topic URL that
// the admin's phone subscribes to.
package notify

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/easyvege/backend/internal/orders"
)

// Ntfy posts notifications asynchronously. The zero topic disables it.
type Ntfy struct {
	endpoint string // e.g. https://ntfy.sh/easyvege-orders-...
	token    string // optional access token, sent as "Authorization: Bearer <token>"
	client   *http.Client
	log      *slog.Logger
	wg       sync.WaitGroup
}

// NewNtfy returns a notifier for baseURL/topic, or nil if topic is empty.
// A nil *Ntfy is safe to use and does nothing. token is optional: when set,
// every post is authenticated with it, so ntfy rate-limits per account rather
// than per (possibly shared) IP address.
func NewNtfy(baseURL, topic, token string, log *slog.Logger) *Ntfy {
	if topic == "" {
		return nil
	}
	return &Ntfy{
		endpoint: strings.TrimRight(baseURL, "/") + "/" + url.PathEscape(topic),
		token:    token,
		client:   &http.Client{Timeout: 10 * time.Second},
		log:      log,
	}
}

// OrderPlaced notifies the admin about a new order. It returns immediately:
// the HTTP call runs in its own goroutine with its own timeout, so a slow or
// failing ntfy never delays or fails the customer's (already committed) order.
// Failures are only logged.
func (n *Ntfy) OrderPlaced(o orders.Order) {
	if n == nil {
		return
	}
	title, body := orderMessage(o)
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := n.post(ctx, title, body); err != nil {
			n.log.Warn("ntfy notification failed; the order itself is saved",
				"order_id", o.ID, "authenticated", n.token != "", "err", err)
		}
	}()
}

// Wait blocks until in-flight notifications finish (used on shutdown).
func (n *Ntfy) Wait() {
	if n != nil {
		n.wg.Wait()
	}
}

func (n *Ntfy) post(ctx context.Context, title, body string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.endpoint, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Title", title)
	req.Header.Set("Tags", "shopping_cart")
	if n.token != "" {
		req.Header.Set("Authorization", "Bearer "+n.token)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy returned %s", resp.Status)
	}
	return nil
}

// orderMessage builds the notification text, e.g.
//
//	title: New order: Green Leaf Cafe
//	body:  Tomato: 5 kg
//	       Spinach: 3 bunch
//	       Order 6f1c... - hold expires 2026-12-19 10:04 UTC
func orderMessage(o orders.Order) (title, body string) {
	var b strings.Builder
	for _, it := range o.Items {
		fmt.Fprintf(&b, "%s: %s %s\n", it.ProductName, it.Quantity, it.Unit)
	}
	fmt.Fprintf(&b, "Order %s - hold expires %s", o.ID, o.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"))
	// HTTP header values must be single-line; company names are user input.
	company := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, o.CompanyName)
	// RFC 2047 keeps non-ASCII names (e.g. "Café") intact; ASCII is left as-is.
	return mime.QEncoding.Encode("utf-8", "New order: "+company), b.String()
}
