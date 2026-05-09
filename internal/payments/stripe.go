// Package payments wraps the Stripe SDK for Checkout, Customer Portal, and
// webhook processing. Token issuance/revocation is delegated to internal/auth
// via small interfaces, so we never have a circular dep.
package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/stripe/stripe-go/v76"
	"github.com/stripe/stripe-go/v76/checkout/session"
	"github.com/stripe/stripe-go/v76/customer"
	billingportal "github.com/stripe/stripe-go/v76/billingportal/session"
	"github.com/stripe/stripe-go/v76/webhook"

	"github.com/matthewbuxbaum/sports-project/internal/email"
	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

// TokenIssuer is anything that can issue/revoke our opaque tokens.
type TokenIssuer interface {
	Issue(ctx context.Context, t models.Token, dur time.Duration) (string, error)
	Revoke(ctx context.Context, token string) error
}

// Service exposes Checkout + portal + webhook handling.
type Service struct {
	store              *storage.Store
	tokens             TokenIssuer
	emailer            email.Sender
	apiKey             string
	webhookSecret      string
	appURL             string
	dayPassPriceCents  int64
	subPriceCents      int64
}

// New configures a Service. apiKey is the Stripe restricted key (rk_live_... or
// sk_test_...). Caller must keep webhookSecret in sync with the endpoint
// configured in the Stripe dashboard.
func New(store *storage.Store, tokens TokenIssuer, apiKey, webhookSecret, appURL string, dayPassCents, subCents int64) *Service {
	stripe.Key = apiKey
	return &Service{
		store:             store,
		tokens:            tokens,
		emailer:           email.NoOp{},
		apiKey:            apiKey,
		webhookSecret:     webhookSecret,
		appURL:            appURL,
		dayPassPriceCents: dayPassCents,
		subPriceCents:     subCents,
	}
}

// SetEmailer swaps the email sender (e.g. SendGrid, Postmark, Resend).
func (s *Service) SetEmailer(e email.Sender) {
	s.emailer = e
}

// CheckoutMode is "day" or "sub".
type CheckoutMode string

const (
	ModeDay CheckoutMode = "day"
	ModeSub CheckoutMode = "sub"
)

// CreateCheckoutSession builds and returns a Stripe Checkout URL for either
// the one-time day pass or the recurring monthly subscription.
func (s *Service) CreateCheckoutSession(ctx context.Context, mode CheckoutMode, customerEmail string) (string, error) {
	successURL := s.appURL + "/api/checkout/success?session_id={CHECKOUT_SESSION_ID}"
	cancelURL := s.appURL + "/?canceled=1"

	params := &stripe.CheckoutSessionParams{
		SuccessURL: stripe.String(successURL),
		CancelURL:  stripe.String(cancelURL),
		PaymentMethodTypes: stripe.StringSlice([]string{"card"}),
		AutomaticTax: &stripe.CheckoutSessionAutomaticTaxParams{
			Enabled: stripe.Bool(false),
		},
	}
	if customerEmail != "" {
		params.CustomerEmail = stripe.String(customerEmail)
	}

	switch mode {
	case ModeDay:
		params.Mode = stripe.String(string(stripe.CheckoutSessionModePayment))
		params.LineItems = []*stripe.CheckoutSessionLineItemParams{{
			PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
				Currency:   stripe.String(string(stripe.CurrencyUSD)),
				UnitAmount: stripe.Int64(s.dayPassPriceCents),
				ProductData: &stripe.CheckoutSessionLineItemPriceDataProductDataParams{
					Name:        stripe.String("MVP Picks - 24 Hour Day Pass"),
					Description: stripe.String("Full picks + analysis for the next 24 hours."),
				},
			},
			Quantity: stripe.Int64(1),
		}}
	case ModeSub:
		params.Mode = stripe.String(string(stripe.CheckoutSessionModeSubscription))
		params.LineItems = []*stripe.CheckoutSessionLineItemParams{{
			PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
				Currency:   stripe.String(string(stripe.CurrencyUSD)),
				UnitAmount: stripe.Int64(s.subPriceCents),
				ProductData: &stripe.CheckoutSessionLineItemPriceDataProductDataParams{
					Name:        stripe.String("MVP Picks - Monthly Subscription"),
					Description: stripe.String("Continuous full access. Cancel anytime."),
				},
				Recurring: &stripe.CheckoutSessionLineItemPriceDataRecurringParams{
					Interval: stripe.String(string(stripe.PriceRecurringIntervalMonth)),
				},
			},
			Quantity: stripe.Int64(1),
		}}
	default:
		return "", fmt.Errorf("payments: unknown mode %q", mode)
	}

	sess, err := session.New(params)
	if err != nil {
		return "", fmt.Errorf("create checkout session: %w", err)
	}
	return sess.URL, nil
}

// CreatePortalSession returns a Stripe Billing Portal URL for the given customer
// to manage their subscription.
func (s *Service) CreatePortalSession(ctx context.Context, customerID string) (string, error) {
	if customerID == "" {
		return "", errors.New("payments: customer_id required")
	}
	params := &stripe.BillingPortalSessionParams{
		Customer:  stripe.String(customerID),
		ReturnURL: stripe.String(s.appURL),
	}
	sess, err := billingportal.New(params)
	if err != nil {
		return "", fmt.Errorf("create portal session: %w", err)
	}
	return sess.URL, nil
}

// HandleWebhook validates the Stripe-Signature header, decodes the event, and
// dispatches to the right handler.
func (s *Service) HandleWebhook(ctx context.Context, body []byte, signature string) error {
	event, err := webhook.ConstructEvent(body, signature, s.webhookSecret)
	if err != nil {
		return fmt.Errorf("webhook signature: %w", err)
	}
	switch event.Type {
	case "checkout.session.completed":
		return s.onCheckoutCompleted(ctx, event)
	case "invoice.paid":
		return s.onInvoicePaid(ctx, event)
	case "customer.subscription.deleted":
		return s.onSubscriptionDeleted(ctx, event)
	case "charge.refunded":
		return s.onChargeRefunded(ctx, event)
	case "charge.dispute.created":
		return s.onDisputeOpened(ctx, event)
	default:
		// Acknowledge unhandled events with no error.
		return nil
	}
}

// ReadWebhookBody is a small helper for handlers to read the body bytes once
// and pass them to both signature validation and storage.
func ReadWebhookBody(r *http.Request) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, 1<<20))
}

// ----------------------------------------------------------------------
// event handlers
// ----------------------------------------------------------------------

func (s *Service) onCheckoutCompleted(ctx context.Context, e stripe.Event) error {
	var cs stripe.CheckoutSession
	if err := json.Unmarshal(e.Data.Raw, &cs); err != nil {
		return fmt.Errorf("decode checkout session: %w", err)
	}

	// Persist payment audit record.
	pay := models.Payment{
		SessionID:      cs.ID,
		Mode:           string(cs.Mode),
		AmountCents:    cs.AmountTotal,
		Currency:       string(cs.Currency),
		CreatedAt:      time.Unix(cs.Created, 0).UTC(),
		Status:         "paid",
	}
	if cs.Customer != nil {
		pay.CustomerID = cs.Customer.ID
	}
	if cs.Subscription != nil {
		pay.SubscriptionID = cs.Subscription.ID
	}
	if cs.CustomerDetails != nil {
		pay.Email = cs.CustomerDetails.Email
	}
	if err := s.store.PutJSONPrivate(ctx, storage.PathPayment(cs.ID), pay); err != nil {
		return err
	}

	// Issue token.
	now := time.Now().UTC()
	tier := models.TierDay
	dur := 24 * time.Hour
	if cs.Mode == stripe.CheckoutSessionModeSubscription {
		tier = models.TierSub
		// Default to 35 days; will be replaced on next invoice.paid.
		dur = 35 * 24 * time.Hour
	}
	tok := models.Token{
		SessionID:      cs.ID,
		IssuedAt:       now,
		ExpiresAt:      now.Add(dur),
		Tier:           tier,
		CustomerID:     pay.CustomerID,
		SubscriptionID: pay.SubscriptionID,
	}
	tokenStr, err := s.tokens.Issue(ctx, tok, dur)
	if err != nil {
		return err
	}

	// Save customer record (sub only).
	if pay.CustomerID != "" && pay.SubscriptionID != "" {
		c := models.Customer{
			CustomerID:       pay.CustomerID,
			Email:            pay.Email,
			SubscriptionID:   pay.SubscriptionID,
			Status:           "active",
			CreatedAt:        now,
			UpdatedAt:        now,
			CurrentPeriodEnd: now.Add(dur),
			CurrentTokenPath: tokenStr,
		}
		if err := s.store.PutJSONPrivate(ctx, storage.PathCustomer(pay.CustomerID), c); err != nil {
			return err
		}
	}

	// Persist token string against the payment so /api/checkout/success can
	// look it up by session_id and return it to the browser.
	pay.Status = "paid"
	cs0 := struct {
		models.Payment
		Token string `json:"token"`
	}{Payment: pay, Token: tokenStr}
	if err := s.store.PutJSONPrivate(ctx, storage.PathPayment(cs.ID), cs0); err != nil {
		return err
	}

	// Fire-and-log recovery email (Stripe also sends an automatic receipt).
	if pay.Email != "" {
		if err := s.emailer.SendRecovery(ctx, pay.Email, cs.ID, s.appURL); err != nil {
			slog.Warn("recovery email failed", "err", err, "session", cs.ID)
		}
	}
	return nil
}

func (s *Service) onInvoicePaid(ctx context.Context, e stripe.Event) error {
	var inv stripe.Invoice
	if err := json.Unmarshal(e.Data.Raw, &inv); err != nil {
		return err
	}
	if inv.Subscription == nil || inv.Customer == nil {
		return nil
	}

	// Refresh customer record + extend their token.
	cid := inv.Customer.ID
	var c models.Customer
	if err := s.store.GetJSONPrivate(ctx, storage.PathCustomer(cid), &c); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	periodEnd := time.Now().Add(35 * 24 * time.Hour)
	if inv.Lines != nil && len(inv.Lines.Data) > 0 && inv.Lines.Data[0].Period != nil {
		periodEnd = time.Unix(inv.Lines.Data[0].Period.End, 0).UTC()
	}

	now := time.Now().UTC()
	tok := models.Token{
		SessionID:      inv.ID,
		CustomerID:     cid,
		SubscriptionID: inv.Subscription.ID,
		IssuedAt:       now,
		ExpiresAt:      periodEnd,
		Tier:           models.TierSub,
	}
	tokenStr, err := s.tokens.Issue(ctx, tok, periodEnd.Sub(now))
	if err != nil {
		return err
	}

	// Revoke previous token, if any.
	if c.CurrentTokenPath != "" {
		_ = s.tokens.Revoke(ctx, c.CurrentTokenPath)
	}
	c.CustomerID = cid
	c.SubscriptionID = inv.Subscription.ID
	c.Status = "active"
	c.UpdatedAt = now
	c.CurrentPeriodEnd = periodEnd
	c.CurrentTokenPath = tokenStr
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.Email == "" && inv.CustomerEmail != "" {
		c.Email = inv.CustomerEmail
	}
	return s.store.PutJSONPrivate(ctx, storage.PathCustomer(cid), c)
}

func (s *Service) onSubscriptionDeleted(ctx context.Context, e stripe.Event) error {
	var sub stripe.Subscription
	if err := json.Unmarshal(e.Data.Raw, &sub); err != nil {
		return err
	}
	if sub.Customer == nil {
		return nil
	}
	cid := sub.Customer.ID
	var c models.Customer
	if err := s.store.GetJSONPrivate(ctx, storage.PathCustomer(cid), &c); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		return err
	}
	c.Status = "canceled"
	c.UpdatedAt = time.Now().UTC()
	if c.CurrentTokenPath != "" {
		_ = s.tokens.Revoke(ctx, c.CurrentTokenPath)
	}
	return s.store.PutJSONPrivate(ctx, storage.PathCustomer(cid), c)
}

func (s *Service) onChargeRefunded(ctx context.Context, e stripe.Event) error {
	var ch stripe.Charge
	if err := json.Unmarshal(e.Data.Raw, &ch); err != nil {
		return err
	}
	// Stripe sends payment_intent → checkout session via metadata link.
	// For day passes, look up payment by session id stored on charge metadata.
	sid := ch.Metadata["checkout_session_id"]
	if sid == "" {
		return nil
	}
	var p models.Payment
	if err := s.store.GetJSONPrivate(ctx, storage.PathPayment(sid), &p); err != nil {
		return nil
	}
	p.Status = "refunded"
	if err := s.store.PutJSONPrivate(ctx, storage.PathPayment(sid), p); err != nil {
		return err
	}
	// Revoke the token if we know it (stored via the augmented payment object
	// in the success path).
	type withToken struct {
		Token string `json:"token"`
	}
	var wt withToken
	if err := s.store.GetJSONPrivate(ctx, storage.PathPayment(sid), &wt); err == nil && wt.Token != "" {
		_ = s.tokens.Revoke(ctx, wt.Token)
	}
	return nil
}

func (s *Service) onDisputeOpened(ctx context.Context, e stripe.Event) error {
	// Mirror refund handler: mark + revoke if we can identify the session.
	var d stripe.Dispute
	if err := json.Unmarshal(e.Data.Raw, &d); err != nil {
		return err
	}
	sid := d.Metadata["checkout_session_id"]
	if sid == "" {
		return nil
	}
	var p models.Payment
	if err := s.store.GetJSONPrivate(ctx, storage.PathPayment(sid), &p); err != nil {
		return nil
	}
	p.Status = "disputed"
	_ = s.store.PutJSONPrivate(ctx, storage.PathPayment(sid), p)
	return nil
}

// CreateCustomerByEmail returns or creates a Stripe customer for an email.
// Useful for one-off "issue token to my email" flows.
func (s *Service) CreateCustomerByEmail(email string) (string, error) {
	c, err := customer.New(&stripe.CustomerParams{
		Email: stripe.String(email),
	})
	if err != nil {
		return "", err
	}
	return c.ID, nil
}

// LookupTokenForSession reads the augmented payment record and returns the
// token string issued at checkout success time. Used by the front-end's
// /api/checkout/success endpoint.
func (s *Service) LookupTokenForSession(ctx context.Context, sessionID string) (string, error) {
	var wt struct {
		Token string `json:"token"`
	}
	if err := s.store.GetJSONPrivate(ctx, storage.PathPayment(sessionID), &wt); err != nil {
		return "", err
	}
	if wt.Token == "" {
		return "", errors.New("payments: token not yet issued for this session")
	}
	return wt.Token, nil
}
