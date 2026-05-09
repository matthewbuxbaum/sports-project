# sports-project (MVP Picks)

Mobile-first sports-odds analysis web app. An AI agent named **MVP** pulls lines from The Odds API, runs Claude-powered analysis (with line-movement and historical-results context), and publishes picks. Tiered monetization: free **Pick of the Day** per sport, **$2 / 24h** day pass, or **$12 / mo** subscription via Stripe + Apple Pay. Public, transparent accuracy dashboard.

## Architecture

- **Backend**: Go 1.22+, [chi](https://github.com/go-chi/chi) router, deployed to Cloud Run
- **Worker**: Cloud Run Job triggered by Cloud Scheduler (~ every 30 min during active hours; lower frequency on free Odds API tier)
- **AI**: Anthropic Claude via HTTP, structured tool-use, JSON output
- **Storage**: two GCS buckets - `sports-project-data` (private) and `sports-project-public` (read-only accuracy rollups)
- **Sessions**: GCS-backed opaque bearer tokens (no JWT, no signing keys); 60s in-memory LRU cache
- **Payments**: Stripe Checkout (one-time + subscription), Customer Portal, webhooks
- **Frontend**: vanilla HTML/JS, Tailwind + daisyUI `corporate` theme; inline SVG for visualizations

## Repo layout

```
sports-project/
  cmd/
    server/main.go        API server entrypoint
    worker/main.go        Background worker entrypoint
  internal/
    api/                  HTTP handlers + routes
    auth/                 Token store, tier middleware
    payments/             Stripe wrapper + webhook
    odds/                 The Odds API client
    results/              ESPN scoreboard client (historical outcomes)
    agent/                Claude agent + tools
    storage/              GCS storage layer
    models/               Shared types
    settle/               Per-market pick settlement
    rollup/               Accuracy rollup builder
    pickofday/            Pick of the Day selector
    config/               Env + secret loading
  web/
    index.html
    package.json          Tailwind/daisyUI build only
    tailwind.config.js
    src/input.css
    js/                   app.js, api.js, dashboard.js, cards.js, visualizations.js, checkout.js
  prompts/                MVP agent system + analysis prompts
  config/
    seasons.yaml          Per-sport season start dates
    sports.yaml           Active sports config
  deploy/
    Dockerfile
    cloudbuild.yaml
    service.yaml          Cloud Run service spec
    worker-job.yaml       Cloud Run Job spec
  scripts/
    gcp-bootstrap.sh      One-time GCP resource setup
    stripe-listen.sh      Forward Stripe webhooks to localhost during dev
  testdata/
    odds-sample.json      Mock Odds API response for offline dev
```

## Setup (one-time)

### 1. Local prerequisites

- [Go 1.22+](https://go.dev/dl/)
- [Node.js 20+](https://nodejs.org/) (for Tailwind build only)
- [gcloud CLI](https://cloud.google.com/sdk/docs/install)
- [Stripe CLI](https://stripe.com/docs/stripe-cli) (for webhook forwarding in dev)
- Git + a GitHub auth method

### 2. GCP bootstrap

```bash
# Auth and set defaults
gcloud auth login
gcloud auth application-default login
gcloud config set project sports-project
gcloud config set run/region us-central1

# Run the bootstrap script (idempotent - safe to re-run)
chmod +x scripts/gcp-bootstrap.sh
./scripts/gcp-bootstrap.sh
```

This enables required APIs, creates the GCS buckets with correct lifecycle/CORS policies, creates service accounts with least-privilege roles, creates the Artifact Registry repo, and creates the empty `stripe-webhook-secret` placeholder (you'll fill it in step 4).

The pre-existing secrets (`claude-sdk-api-key`, `odds-api-key`, `stripe-sports-api-key`) are referenced as-is.

### 3. Local env file

Copy `.env.example` to `.env` and edit values. The defaults work for local dev with mock data; only fill in `ANTHROPIC_API_KEY`, `ODDS_API_KEY`, `STRIPE_API_KEY` when you want to hit live APIs locally (otherwise leave blank and the app uses Secret Manager via ADC, or `--mock` mode).

### 4. Stripe webhook forwarding (dev only)

In one terminal:

```bash
stripe login                               # one-time
./scripts/stripe-listen.sh                 # forwards Stripe events to http://localhost:8080
```

The CLI prints a `whsec_...`. Add it to `.env` as `STRIPE_WEBHOOK_SECRET=whsec_...` (or store in Secret Manager as `stripe-webhook-secret` for prod).

### 5. Frontend build

```bash
cd web
npm install
npm run build:css            # one-shot
# or:
npm run watch:css            # rebuilds on save
```

### 6. Run locally

```bash
# Server (in another terminal)
go run ./cmd/server

# Worker, one-shot
go run ./cmd/worker --once

# Worker with mock Odds API data (no quota cost)
go run ./cmd/worker --once --mock
```

Visit http://localhost:8080.

## Configuration via environment

See `.env.example` for the full list. Key vars:

| Var | Purpose | Default |
|---|---|---|
| `PORT` | Server port | `8080` |
| `GCP_PROJECT` | GCP project ID | `sports-project` |
| `GCS_PRIVATE_BUCKET` | Private data bucket | `sports-project-data` |
| `GCS_PUBLIC_BUCKET` | Public rollups bucket | `sports-project-public` |
| `ODDS_API_KEY` | Odds API key (or via Secret Manager) | (empty) |
| `ODDS_API_TIER` | `free` or `paid` | `free` |
| `ANTHROPIC_API_KEY` | Claude key (or via Secret Manager) | (empty) |
| `STRIPE_API_KEY` | Stripe restricted key (or via Secret Manager) | (empty) |
| `STRIPE_WEBHOOK_SECRET` | Webhook signing secret | (empty) |
| `ACTIVE_SPORTS` | Comma-separated sport keys | `americanfootball_nfl` |
| `POLL_INTERVAL_MIN` | Worker poll interval | `360` (6h, free-tier safe) |
| `MOCK_ODDS` | Use testdata instead of live API | `false` |
| `APP_URL` | Public URL (for Stripe redirects) | `http://localhost:8080` |

## Compliance

- 18+ minimum age gate on first paywall interaction
- Footer disclaimer: "For information and entertainment only. Not betting advice."
- Geo-detection via `X-Appengine-Country` header (Cloud Run); soft warning in restricted jurisdictions

## Deployment

```bash
gcloud builds submit --config=deploy/cloudbuild.yaml
```

This builds the Docker image, pushes to Artifact Registry, deploys the API to Cloud Run, and (re)creates the worker Cloud Run Job. Cloud Scheduler triggers the worker on a cron schedule.

## License

Private. All rights reserved.
