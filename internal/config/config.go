// Package config loads configuration from environment + Secret Manager.
// Secrets fall back to env vars (e.g. ANTHROPIC_API_KEY) when running locally
// without ADC; in production, env vars stay empty and Secret Manager is queried.
package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	secretmanager "cloud.google.com/go/secretmanager/apiv1"
	"cloud.google.com/go/secretmanager/apiv1/secretmanagerpb"
)

// Config holds resolved runtime configuration. Build with Load.
type Config struct {
	Port    string
	AppURL  string
	LogLvl  string

	GCPProject       string
	GCPRegion        string
	PrivateBucket    string
	PublicBucket     string

	AnthropicAPIKey string
	AnthropicModel  string

	OddsAPIKey  string
	OddsAPITier string // "free" | "paid"

	StripeAPIKey        string
	StripeWebhookSecret string

	ActiveSports     []string
	ActiveMarkets    []string
	ActiveRegion     string
	PollIntervalMin  int
	MockOdds         bool

	PriceDayPassCents int64
	PriceSubCents     int64
}

// Load resolves env vars, then fills in any blank secrets via Secret Manager.
func Load(ctx context.Context) (*Config, error) {
	c := &Config{
		Port:              env("PORT", "8080"),
		AppURL:            env("APP_URL", "http://localhost:8080"),
		LogLvl:            env("LOG_LEVEL", "info"),
		GCPProject:        env("GCP_PROJECT", "sports-project"),
		GCPRegion:         env("GCP_REGION", "us-central1"),
		PrivateBucket:     env("GCS_PRIVATE_BUCKET", "sports-project-data"),
		PublicBucket:      env("GCS_PUBLIC_BUCKET", "sports-project-public"),
		AnthropicAPIKey:   os.Getenv("ANTHROPIC_API_KEY"),
		AnthropicModel:    env("ANTHROPIC_MODEL", "claude-sonnet-4-5"),
		OddsAPIKey:        os.Getenv("ODDS_API_KEY"),
		OddsAPITier:       env("ODDS_API_TIER", "free"),
		StripeAPIKey:      os.Getenv("STRIPE_API_KEY"),
		StripeWebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET"),
		ActiveSports:      splitCSV(env("ACTIVE_SPORTS", "americanfootball_nfl")),
		ActiveMarkets:     splitCSV(env("ACTIVE_MARKETS", "h2h,spreads,totals")),
		ActiveRegion:      env("ACTIVE_REGION", "us"),
		PollIntervalMin:   atoi(env("POLL_INTERVAL_MIN", "360"), 360),
		MockOdds:          env("MOCK_ODDS", "false") == "true",
		PriceDayPassCents: atoi64(env("PRICE_DAY_PASS_USD_CENTS", "200"), 200),
		PriceSubCents:     atoi64(env("PRICE_SUBSCRIPTION_USD_CENTS", "1200"), 1200),
	}

	// Resolve any missing secrets via Secret Manager (no-op if all already set).
	if err := c.resolveSecrets(ctx); err != nil {
		return nil, fmt.Errorf("resolve secrets: %w", err)
	}

	return c, nil
}

func (c *Config) resolveSecrets(ctx context.Context) error {
	pairs := []struct {
		fld    *string
		secret string
	}{
		{&c.AnthropicAPIKey, env("ANTHROPIC_SECRET_NAME", "claude-sdk-api-key")},
		{&c.OddsAPIKey, env("ODDS_SECRET_NAME", "odds-api-key")},
		{&c.StripeAPIKey, env("STRIPE_SECRET_NAME", "stripe-sports-api-key")},
		{&c.StripeWebhookSecret, env("STRIPE_WEBHOOK_SECRET_NAME", "stripe-webhook-secret")},
	}
	allSet := true
	for _, p := range pairs {
		if *p.fld == "" {
			allSet = false
			break
		}
	}
	if allSet {
		return nil
	}

	client, err := secretmanager.NewClient(ctx)
	if err != nil {
		return fmt.Errorf("secretmanager client: %w", err)
	}
	defer client.Close()

	for _, p := range pairs {
		if *p.fld != "" {
			continue
		}
		val, err := readSecret(ctx, client, c.GCPProject, p.secret)
		if err != nil {
			// stripe-webhook-secret may legitimately be empty in dev; only warn.
			if errors.Is(err, errSecretEmpty) {
				continue
			}
			return fmt.Errorf("secret %q: %w", p.secret, err)
		}
		*p.fld = val
	}
	return nil
}

var errSecretEmpty = errors.New("secret has no enabled version")

func readSecret(ctx context.Context, c *secretmanager.Client, project, name string) (string, error) {
	req := &secretmanagerpb.AccessSecretVersionRequest{
		Name: fmt.Sprintf("projects/%s/secrets/%s/versions/latest", project, name),
	}
	resp, err := c.AccessSecretVersion(ctx, req)
	if err != nil {
		return "", err
	}
	if resp.Payload == nil || len(resp.Payload.Data) == 0 {
		return "", errSecretEmpty
	}
	return strings.TrimSpace(string(resp.Payload.Data)), nil
}

// helpers
func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
func atoi(s string, def int) int {
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	return def
}
func atoi64(s string, def int64) int64 {
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	return def
}
