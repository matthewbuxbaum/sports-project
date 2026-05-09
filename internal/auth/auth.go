// Package auth implements the GCS-backed opaque-token paywall.
//
// Token format: "mvp_YYYYMMDD_<32 hex>". The date prefix lets us derive the
// GCS path without parsing the body, and lets a lifecycle rule scope deletes.
//
// Each token is stored at tokens/{YYYY-MM-DD}/{32hex}.json with metadata
// `tier=day|sub` so the lifecycle policy can target day passes only.
//
// Lookups are cached in an in-memory LRU (60s TTL) so the typical request
// path is O(1) and never hits GCS for repeat requests within a minute.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

// Errors.
var (
	ErrInvalidToken = errors.New("auth: invalid token")
	ErrExpired      = errors.New("auth: token expired")
	ErrRevoked      = errors.New("auth: token revoked")
)

// Store issues, looks up, and revokes opaque tokens against GCS.
type Store struct {
	store *storage.Store
	cache *expirable.LRU[string, models.Token]
}

// NewStore returns an auth store with a 60s LRU cache (size 4096).
func NewStore(s *storage.Store) *Store {
	c := expirable.NewLRU[string, models.Token](4096, nil, 60*time.Second)
	return &Store{store: s, cache: c}
}

// Issue creates a new token, persists it, caches it, and returns the opaque
// string. duration is the TTL (24h for day pass; CurrentPeriodEnd-Now for sub).
func (s *Store) Issue(ctx context.Context, t models.Token, duration time.Duration) (string, error) {
	now := time.Now().UTC()
	if t.IssuedAt.IsZero() {
		t.IssuedAt = now
	}
	if t.ExpiresAt.IsZero() {
		t.ExpiresAt = now.Add(duration)
	}
	if t.V == 0 {
		t.V = 1
	}
	t.Valid = true
	if len(t.Scope) == 0 {
		t.Scope = []string{"odds"}
	}

	dateStr := t.IssuedAt.UTC().Format("20060102")
	rnd, err := randomHex(16)
	if err != nil {
		return "", err
	}
	tokenStr := fmt.Sprintf("mvp_%s_%s", dateStr, rnd)
	objPath := storage.PathToken(t.IssuedAt.UTC().Format("2006-01-02"), rnd)

	meta := map[string]string{"tier": string(t.Tier)}
	if err := s.store.PutJSONWithMeta(ctx, objPath, t, meta); err != nil {
		return "", fmt.Errorf("persist token: %w", err)
	}
	s.cache.Add(tokenStr, t)
	return tokenStr, nil
}

// Lookup parses the token, fetches it from cache or GCS, and validates
// expiry + Valid flag.
func (s *Store) Lookup(ctx context.Context, token string) (models.Token, error) {
	if cached, ok := s.cache.Get(token); ok {
		return validate(cached)
	}
	date, rnd, err := parseToken(token)
	if err != nil {
		return models.Token{}, err
	}
	var t models.Token
	if err := s.store.GetJSONPrivate(ctx, storage.PathToken(date, rnd), &t); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return models.Token{}, ErrInvalidToken
		}
		return models.Token{}, err
	}
	s.cache.Add(token, t)
	return validate(t)
}

// Revoke flips the token's Valid flag to false and writes back to GCS.
// Used by Stripe webhook on charge.refunded / charge.dispute.created /
// customer.subscription.deleted.
func (s *Store) Revoke(ctx context.Context, token string) error {
	date, rnd, err := parseToken(token)
	if err != nil {
		return err
	}
	objPath := storage.PathToken(date, rnd)
	var t models.Token
	if err := s.store.GetJSONPrivate(ctx, objPath, &t); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil // already gone, treat as success
		}
		return err
	}
	t.Valid = false
	if err := s.store.PutJSONWithMeta(ctx, objPath, t, map[string]string{"tier": string(t.Tier), "revoked": "true"}); err != nil {
		return err
	}
	s.cache.Remove(token)
	return nil
}

// ----------------------------------------------------------------------
// Tier middleware
// ----------------------------------------------------------------------

// ctxKey is unexported so request handlers must use accessor functions.
type ctxKey int

const (
	ctxTier ctxKey = iota
	ctxSub
)

// Middleware reads Authorization: Bearer <token>, looks up the token, and
// stamps Tier + SessionID into the request context. Free tier is the default.
func Middleware(s *Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tier := models.TierFree
			session := ""
			if tok := bearer(r); tok != "" {
				if rec, err := s.Lookup(r.Context(), tok); err == nil {
					tier = rec.Tier
					session = rec.SessionID
				}
			}
			ctx := setTier(r.Context(), tier, session)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func setTier(ctx context.Context, tier models.Tier, session string) context.Context {
	ctx = context.WithValue(ctx, ctxTier, tier)
	ctx = context.WithValue(ctx, ctxSub, session)
	return ctx
}

// TierFromContext returns the request's effective tier (free/day/sub).
func TierFromContext(ctx context.Context) models.Tier {
	if v, ok := ctx.Value(ctxTier).(models.Tier); ok {
		return v
	}
	return models.TierFree
}

// SessionFromContext returns the Stripe session id, if any.
func SessionFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(ctxSub).(string); ok {
		return v
	}
	return ""
}

// IsPaid reports whether the current request has paid access.
func IsPaid(ctx context.Context) bool {
	t := TierFromContext(ctx)
	return t == models.TierDay || t == models.TierSub
}

// ----------------------------------------------------------------------
// helpers
// ----------------------------------------------------------------------

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		return ""
	}
	const p = "Bearer "
	if !strings.HasPrefix(h, p) {
		return ""
	}
	return strings.TrimSpace(h[len(p):])
}

func parseToken(s string) (date, rnd string, err error) {
	if !strings.HasPrefix(s, "mvp_") {
		return "", "", ErrInvalidToken
	}
	parts := strings.SplitN(s[len("mvp_"):], "_", 2)
	if len(parts) != 2 || len(parts[0]) != 8 || len(parts[1]) != 32 {
		return "", "", ErrInvalidToken
	}
	d := parts[0]
	formatted := d[:4] + "-" + d[4:6] + "-" + d[6:8]
	return formatted, parts[1], nil
}

func validate(t models.Token) (models.Token, error) {
	if !t.Valid {
		return models.Token{}, ErrRevoked
	}
	if !t.ExpiresAt.IsZero() && t.ExpiresAt.Before(time.Now()) {
		return models.Token{}, ErrExpired
	}
	return t, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
