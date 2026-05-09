// Package storage wraps GCS for both private (data) and public (rollups) buckets.
// JSON-only; all reads/writes use a single helper pair.
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	gcs "cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
)

// Store provides typed read/write helpers backed by a GCS client.
type Store struct {
	client        *gcs.Client
	privateBucket string
	publicBucket  string
}

// New creates a Store. Caller is responsible for calling Close.
func New(ctx context.Context, privateBucket, publicBucket string) (*Store, error) {
	client, err := gcs.NewClient(ctx)
	if err != nil {
		return nil, err
	}
	return &Store{client: client, privateBucket: privateBucket, publicBucket: publicBucket}, nil
}

// Close releases the underlying GCS client.
func (s *Store) Close() error { return s.client.Close() }

// PrivateBucket / PublicBucket expose the configured names.
func (s *Store) PrivateBucket() string { return s.privateBucket }
func (s *Store) PublicBucket() string  { return s.publicBucket }

// ErrNotFound is returned when an object doesn't exist.
var ErrNotFound = errors.New("object not found")

// PutJSONPrivate writes v as JSON to obj in the private bucket.
func (s *Store) PutJSONPrivate(ctx context.Context, obj string, v any) error {
	return s.putJSON(ctx, s.privateBucket, obj, v, nil)
}

// PutJSONPublic writes v as JSON to obj in the public bucket with public-read
// content-type.
func (s *Store) PutJSONPublic(ctx context.Context, obj string, v any) error {
	return s.putJSON(ctx, s.publicBucket, obj, v, map[string]string{
		"Cache-Control": "public, max-age=60",
	})
}

// PutJSONWithMeta writes JSON to private bucket with custom metadata. Used for
// tokens/{date}/{rand}.json with metadata `tier=day` (so lifecycle rule can match).
func (s *Store) PutJSONWithMeta(ctx context.Context, obj string, v any, metadata map[string]string) error {
	w := s.client.Bucket(s.privateBucket).Object(obj).NewWriter(ctx)
	w.ContentType = "application/json"
	if metadata != nil {
		w.Metadata = metadata
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		w.Close()
		return fmt.Errorf("encode %s: %w", obj, err)
	}
	return w.Close()
}

// GetJSONPrivate reads obj from the private bucket into v.
func (s *Store) GetJSONPrivate(ctx context.Context, obj string, v any) error {
	return s.getJSON(ctx, s.privateBucket, obj, v)
}

// GetJSONPublic reads obj from the public bucket into v.
func (s *Store) GetJSONPublic(ctx context.Context, obj string, v any) error {
	return s.getJSON(ctx, s.publicBucket, obj, v)
}

// ListPrivate enumerates object names under prefix in the private bucket.
func (s *Store) ListPrivate(ctx context.Context, prefix string) ([]string, error) {
	return s.list(ctx, s.privateBucket, prefix)
}

// DeletePrivate removes an object from the private bucket.
func (s *Store) DeletePrivate(ctx context.Context, obj string) error {
	if err := s.client.Bucket(s.privateBucket).Object(obj).Delete(ctx); err != nil {
		if errors.Is(err, gcs.ErrObjectNotExist) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

// Exists reports whether an object exists in the private bucket.
func (s *Store) Exists(ctx context.Context, obj string) (bool, error) {
	_, err := s.client.Bucket(s.privateBucket).Object(obj).Attrs(ctx)
	if errors.Is(err, gcs.ErrObjectNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ----------------------------------------------------------------------
// internal helpers
// ----------------------------------------------------------------------

func (s *Store) putJSON(ctx context.Context, bucket, obj string, v any, headers map[string]string) error {
	w := s.client.Bucket(bucket).Object(obj).NewWriter(ctx)
	w.ContentType = "application/json"
	if cc, ok := headers["Cache-Control"]; ok {
		w.CacheControl = cc
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		w.Close()
		return fmt.Errorf("encode %s/%s: %w", bucket, obj, err)
	}
	return w.Close()
}

func (s *Store) getJSON(ctx context.Context, bucket, obj string, v any) error {
	r, err := s.client.Bucket(bucket).Object(obj).NewReader(ctx)
	if err != nil {
		if errors.Is(err, gcs.ErrObjectNotExist) {
			return ErrNotFound
		}
		return fmt.Errorf("open %s/%s: %w", bucket, obj, err)
	}
	defer r.Close()
	body, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("read %s/%s: %w", bucket, obj, err)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode %s/%s: %w", bucket, obj, err)
	}
	return nil
}

func (s *Store) list(ctx context.Context, bucket, prefix string) ([]string, error) {
	it := s.client.Bucket(bucket).Objects(ctx, &gcs.Query{Prefix: prefix})
	var out []string
	for {
		attrs, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		out = append(out, attrs.Name)
	}
	return out, nil
}

// ----------------------------------------------------------------------
// Object-path helpers - the canonical layout from the plan
// ----------------------------------------------------------------------

// PathOddsSnapshot is gs://private/odds/{sport}/{YYYY-MM-DD}/{HHMM}.json.
func PathOddsSnapshot(sport string, t time.Time) string {
	d := t.UTC()
	return fmt.Sprintf("odds/%s/%s/%s.json", sport, d.Format("2006-01-02"), d.Format("1504"))
}

// PathAnalysis is gs://private/analyses/odds/{event_id}.json.
func PathAnalysis(eventID string) string {
	return fmt.Sprintf("analyses/odds/%s.json", eventID)
}

// PathSettledPick is gs://private/picks/{event_id}_{market}.json.
func PathSettledPick(eventID, market string) string {
	return fmt.Sprintf("picks/%s_%s.json", eventID, market)
}

// PathPickOfDay is gs://private/pick-of-day/{YYYY-MM-DD}/{sport}.json.
func PathPickOfDay(sport string, t time.Time) string {
	return fmt.Sprintf("pick-of-day/%s/%s.json", t.UTC().Format("2006-01-02"), sport)
}

// PathOutcome is gs://private/outcomes/{event_id}.json.
func PathOutcome(eventID string) string { return fmt.Sprintf("outcomes/%s.json", eventID) }

// PathPayment is gs://private/payments/{stripe_session_id}.json.
func PathPayment(sessionID string) string { return fmt.Sprintf("payments/%s.json", sessionID) }

// PathCustomer is gs://private/customers/{customer_id}.json.
func PathCustomer(customerID string) string { return fmt.Sprintf("customers/%s.json", customerID) }

// PathToken returns the GCS path for a token, given the date prefix from the
// token string and the random hex portion.
func PathToken(date, rand string) string {
	return fmt.Sprintf("tokens/%s/%s.json", date, rand)
}

// PathSummary is gs://public/accuracy/summary.json.
func PathSummary() string { return "accuracy/summary.json" }

// PathSportDetail is gs://public/accuracy/sports/{sport}/detail.json.
func PathSportDetail(sport string) string {
	return fmt.Sprintf("accuracy/sports/%s/detail.json", sport)
}

// PathDailyHistory is gs://public/accuracy/history/daily/{YYYY-MM-DD}.json.
func PathDailyHistory(t time.Time) string {
	return fmt.Sprintf("accuracy/history/daily/%s.json", t.UTC().Format("2006-01-02"))
}
