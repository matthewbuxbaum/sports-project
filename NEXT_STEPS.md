# Next steps: from this scaffold to a live deployment

This document is intentionally short and operational. The full architecture
lives in the design plan and `README.md`; this is the order of operations to
go from "the files just landed" to "I'm taking real money".

## 0. Sanity check the local copy

```bash
cd ~/Projects/sports-project
ls -la                       # should see go.mod, cmd/, internal/, web/, deploy/, scripts/
go mod tidy                  # downloads + pins all dependencies
go vet ./...                 # quick compile / type check
go test ./...                # runs unit tests (settle/, etc.)
```

If anything fails to compile, fix the imports first. No shell access was
available when this scaffold was generated, so go.sum was not produced and
go.mod versions are conservative defaults.

## 1. Push the scaffold to GitHub

```bash
cd ~/Projects/sports-project
git init
git remote add origin git@github.com:matthewbuxbaum/sports-project.git
git add .
git commit -m "scaffold: MVP Picks - sports odds analyzer (Go + GCS + Stripe)"
git branch -M main
git push -u origin main
```

## 2. GCP bootstrap (one-time)

```bash
gcloud auth login
gcloud auth application-default login
gcloud config set project sports-project
gcloud config set run/region us-central1

chmod +x scripts/gcp-bootstrap.sh
./scripts/gcp-bootstrap.sh
```

The script is idempotent. It enables APIs, creates buckets with the right
ACL/CORS/lifecycle, makes the three service accounts (`sports-api`,
`sports-worker`, `sports-scheduler`), creates the Artifact Registry repo,
adds an empty `stripe-webhook-secret` placeholder, and binds Cloud Build's
service account to the roles it needs to deploy.

## 3. Local frontend + run

```bash
cd web && npm install && cd ..
make css                     # one-shot Tailwind build
make worker-mock             # writes a mock odds snapshot + analyses (uses Claude key)
make server                  # API on http://localhost:8080
```

You should see the dashboard, sport tabs (NFL by default), the mock games as
locked teaser cards, and the Pick of the Day banner.

To exercise checkout end-to-end locally:

```bash
# Terminal A
make server
# Terminal B
./scripts/stripe-listen.sh   # forwards Stripe webhooks to /api/webhooks/stripe
                             # copy the printed whsec_... into .env as STRIPE_WEBHOOK_SECRET
# Terminal C
stripe trigger checkout.session.completed
```

## 4. First deploy

```bash
gcloud builds submit --config=deploy/cloudbuild.yaml
./deploy/scheduler.sh
```

Cloud Build will:
1. Build the multi-stage Docker image (Tailwind CSS + Go server + Go worker).
2. Push to Artifact Registry.
3. Deploy `mvp-picks-api` as a Cloud Run service (public).
4. Deploy `mvp-picks-worker` as a Cloud Run Job.

`scheduler.sh` then registers a Cloud Scheduler cron at `0 */6 * * *` (every 6
hours, free-tier safe). Bump that to `*/30 * * * *` once you're on the paid
Odds API tier.

## 5. Hook up Stripe webhooks (production)

In the Stripe dashboard:
1. Developers -> Webhooks -> Add endpoint
2. URL: `https://<your-cloud-run-url>/api/webhooks/stripe`
3. Events: `checkout.session.completed`, `invoice.paid`,
   `customer.subscription.deleted`, `charge.refunded`, `charge.dispute.created`
4. Copy the signing secret (`whsec_...`):

   ```bash
   echo -n 'whsec_xxx' | gcloud secrets versions add stripe-webhook-secret --data-file=-
   ```

5. Redeploy: `gcloud builds submit --config=deploy/cloudbuild.yaml`

## 6. Apple Pay domain verification

1. Stripe dashboard -> Settings -> Payment methods -> Apple Pay -> Add new
   domain.
2. Stripe gives you a file. Replace
   `web/.well-known/apple-developer-merchantid-domain-association.txt` with
   the exact contents Stripe provides.
3. Redeploy. Stripe should mark the domain as verified within a minute.

## 7. Custom domain (optional but recommended)

```bash
gcloud run domain-mappings create \
  --service=mvp-picks-api --domain=picks.yourdomain.com --region=us-central1
```

Update DNS as instructed. Update `APP_URL` to the new HTTPS origin in the
Cloud Run env vars (`gcloud run services update mvp-picks-api --update-env-vars=APP_URL=https://picks.yourdomain.com`).

## 8. Smoke-test in prod

- Hit `/healthz` — expect `{"ok": true, ...}`.
- Hit `/api/sports` — expect `[{"key":"americanfootball_nfl","label":"NFL"}]`.
- Trigger a manual worker run: `gcloud run jobs execute mvp-picks-worker --region=us-central1 --wait`.
- Hit `/api/dashboard` — should return the (empty-on-day-1) summary.
- Buy a day pass with Stripe test card `4242 4242 4242 4242`.

## 9. Going live (paid Odds API + real money)

When you upgrade Odds API to paid:
1. Update the secret: `echo -n '<paid_key>' | gcloud secrets versions add odds-api-key --data-file=-`
2. Set `ODDS_API_TIER=paid` in Cloud Run env.
3. Tighten `POLL_INTERVAL_MIN=30` (or 15) in Cloud Scheduler.
4. Optionally enable historical-odds in agent tools.

When you flip Stripe to live mode:
1. Generate a new restricted key in live mode with the same permissions as the
   test key (Checkout sessions write, Customers write, Subscriptions read,
   Invoices read, Customer portal sessions write).
2. Update Secret Manager: `echo -n 'rk_live_xxx' | gcloud secrets versions add stripe-sports-api-key --data-file=-`
3. Recreate the live webhook endpoint and refresh `stripe-webhook-secret`.

## 10. Future v2 (fantasy draft kit) prep

The architecture is designed so v2 only needs:
- A new `/api/fantasy/*` route group + handlers.
- A new agent (same `agent.Agent` core, different `system.embed.md`).
- A new prefix in the private bucket: `fantasy/leagues/`.
- Reuse the same `auth.Token`; just add `"fantasy"` to the token's `scope`.
- Bump prices, toggle the FE.

No infra teardown / rebuild required.
