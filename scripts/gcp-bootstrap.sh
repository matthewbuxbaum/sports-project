#!/usr/bin/env bash
# One-time GCP bootstrap for the sports-project. Idempotent: safe to re-run.
#
# Required: gcloud authed, billing linked, project set.
# Pre-existing secrets used as-is: claude-sdk-api-key, odds-api-key, stripe-sports-api-key.
# This script creates a placeholder for stripe-webhook-secret if it doesn't exist.

set -euo pipefail

PROJECT_ID="${PROJECT_ID:-sports-project}"
REGION="${REGION:-us-central1}"
PRIVATE_BUCKET="${PRIVATE_BUCKET:-sports-project-data}"
PUBLIC_BUCKET="${PUBLIC_BUCKET:-sports-project-public}"

echo "==> project=${PROJECT_ID} region=${REGION}"
gcloud config set project "${PROJECT_ID}" >/dev/null

echo "==> enabling APIs"
gcloud services enable \
  run.googleapis.com \
  cloudbuild.googleapis.com \
  artifactregistry.googleapis.com \
  storage.googleapis.com \
  secretmanager.googleapis.com \
  cloudscheduler.googleapis.com \
  iam.googleapis.com

echo "==> creating buckets (no-op if they already exist)"
if ! gcloud storage buckets describe "gs://${PRIVATE_BUCKET}" >/dev/null 2>&1; then
  gcloud storage buckets create "gs://${PRIVATE_BUCKET}" \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --uniform-bucket-level-access \
    --public-access-prevention
fi
if ! gcloud storage buckets describe "gs://${PUBLIC_BUCKET}" >/dev/null 2>&1; then
  gcloud storage buckets create "gs://${PUBLIC_BUCKET}" \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --uniform-bucket-level-access
fi

echo "==> setting public bucket to read-only-public"
gcloud storage buckets add-iam-policy-binding "gs://${PUBLIC_BUCKET}" \
  --member=allUsers --role=roles/storage.objectViewer >/dev/null

echo "==> setting CORS on public bucket"
TMPDIR=$(mktemp -d)
cat > "${TMPDIR}/cors.json" <<'JSON'
[{
  "origin": ["*"],
  "method": ["GET", "HEAD"],
  "responseHeader": ["Content-Type", "Cache-Control"],
  "maxAgeSeconds": 300
}]
JSON
gcloud storage buckets update "gs://${PUBLIC_BUCKET}" --cors-file="${TMPDIR}/cors.json"

echo "==> setting lifecycle rule on private bucket: auto-delete token objects after 2 days"
# We rely on age (in days) rather than customTimeBefore so the rule applies to
# every token GCS object as soon as it's >= 2 days old. Day-pass tokens have a
# 24h TTL so the lifecycle rule cleans them up within a day of expiry. Sub
# tokens are revalidated and rotated by invoice.paid webhooks.
cat > "${TMPDIR}/lifecycle.json" <<'JSON'
{
  "lifecycle": {
    "rule": [
      {
        "action": {"type": "Delete"},
        "condition": {
          "matchesPrefix": ["tokens/"],
          "age": 2
        }
      }
    ]
  }
}
JSON
gcloud storage buckets update "gs://${PRIVATE_BUCKET}" --lifecycle-file="${TMPDIR}/lifecycle.json"

echo "==> creating Artifact Registry repo (no-op if exists)"
if ! gcloud artifacts repositories describe sports-project --location="${REGION}" >/dev/null 2>&1; then
  gcloud artifacts repositories create sports-project \
    --repository-format=docker \
    --location="${REGION}" \
    --description="Container images for the sports-project app"
fi

echo "==> creating service accounts"
for sa in sports-api sports-worker sports-scheduler; do
  if ! gcloud iam service-accounts describe "${sa}@${PROJECT_ID}.iam.gserviceaccount.com" >/dev/null 2>&1; then
    gcloud iam service-accounts create "${sa}" --display-name="${sa}"
  fi
done

echo "==> binding minimal roles"
# API server: read both buckets, write tokens/payments/customers, read secrets
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:sports-api@${PROJECT_ID}.iam.gserviceaccount.com" \
  --role=roles/storage.objectAdmin >/dev/null
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:sports-api@${PROJECT_ID}.iam.gserviceaccount.com" \
  --role=roles/secretmanager.secretAccessor >/dev/null

# Worker: write to both buckets, read secrets
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:sports-worker@${PROJECT_ID}.iam.gserviceaccount.com" \
  --role=roles/storage.objectAdmin >/dev/null
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:sports-worker@${PROJECT_ID}.iam.gserviceaccount.com" \
  --role=roles/secretmanager.secretAccessor >/dev/null

# Scheduler: invoke Cloud Run Job
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:sports-scheduler@${PROJECT_ID}.iam.gserviceaccount.com" \
  --role=roles/run.invoker >/dev/null

echo "==> creating stripe-webhook-secret placeholder"
if ! gcloud secrets describe stripe-webhook-secret >/dev/null 2>&1; then
  gcloud secrets create stripe-webhook-secret \
    --replication-policy=automatic
  echo "(placeholder)" | gcloud secrets versions add stripe-webhook-secret --data-file=-
fi

echo "==> Cloud Build SA needs deploy + secret access"
PROJECT_NUMBER=$(gcloud projects describe "${PROJECT_ID}" --format='value(projectNumber)')
CLOUDBUILD_SA="${PROJECT_NUMBER}@cloudbuild.gserviceaccount.com"
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:${CLOUDBUILD_SA}" --role=roles/run.admin >/dev/null
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:${CLOUDBUILD_SA}" --role=roles/iam.serviceAccountUser >/dev/null
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:${CLOUDBUILD_SA}" --role=roles/secretmanager.secretAccessor >/dev/null

echo
echo "Bootstrap complete."
echo "Next steps:"
echo "  1. Add a real value to stripe-webhook-secret once the webhook endpoint is live:"
echo "       echo -n 'whsec_xxx' | gcloud secrets versions add stripe-webhook-secret --data-file=-"
echo "  2. Run: gcloud builds submit --config=deploy/cloudbuild.yaml"
echo "  3. Run: ./deploy/scheduler.sh"
