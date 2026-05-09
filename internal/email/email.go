// Package email defines a small Sender interface for post-purchase recovery
// emails. v1 ships with a NoOp + StripeReceipt implementation. v2 can add a
// transactional provider (SendGrid / Postmark / Resend) without touching call
// sites.
package email

import (
	"context"
	"log/slog"
	"net/url"
)

// Sender abstracts post-purchase email delivery.
type Sender interface {
	// SendRecovery sends a recovery email to the given address with a one-click
	// access link to the active token.
	SendRecovery(ctx context.Context, to, sessionID, appURL string) error
}

// NoOp logs and returns nil. Useful in dev/test, or in prod when relying on
// Stripe's automatic receipt emails as the recovery channel.
type NoOp struct{}

// SendRecovery for NoOp logs the recovery link so it appears in Cloud Logging
// alongside the webhook event - making manual recovery operationally trivial
// even before a real email provider is wired in.
func (NoOp) SendRecovery(ctx context.Context, to, sessionID, appURL string) error {
	link := buildRecoveryLink(appURL, sessionID)
	slog.Info("email noop recovery link",
		"to", to,
		"session_id", sessionID,
		"link", link,
	)
	return nil
}

// buildRecoveryLink returns a deep-link the user can paste into their browser
// to get their token back, e.g. "https://app.example.com/?session_id=cs_xxx".
func buildRecoveryLink(appURL, sessionID string) string {
	u, err := url.Parse(appURL)
	if err != nil {
		return appURL + "/?session_id=" + sessionID
	}
	q := u.Query()
	q.Set("session_id", sessionID)
	u.RawQuery = q.Encode()
	return u.String()
}
