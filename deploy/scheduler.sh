#!/usr/bin/env bash
# Create or update Cloud Scheduler job that triggers the worker every 6h.
# Run after the worker job has been deployed via cloudbuild.yaml.
set -euo pipefail

PROJECT_ID="${PROJECT_ID:-sports-project}"
REGION="${REGION:-us-central1}"
JOB_NAME="${JOB_NAME:-mvp-picks-worker-cron}"
WORKER_JOB="${WORKER_JOB:-mvp-picks-worker}"
SCHEDULE="${SCHEDULE:-0 */6 * * *}"   # every 6 hours; tighten when on paid Odds tier
SA="sports-scheduler@${PROJECT_ID}.iam.gserviceaccount.com"
URI="https://${REGION}-run.googleapis.com/apis/run.googleapis.com/v1/namespaces/${PROJECT_ID}/jobs/${WORKER_JOB}:run"

gcloud scheduler jobs create http "${JOB_NAME}" \
  --project="${PROJECT_ID}" \
  --location="${REGION}" \
  --schedule="${SCHEDULE}" \
  --time-zone="America/New_York" \
  --uri="${URI}" \
  --http-method=POST \
  --oauth-service-account-email="${SA}" \
  --oauth-token-scope="https://www.googleapis.com/auth/cloud-platform" \
  2>/dev/null \
|| gcloud scheduler jobs update http "${JOB_NAME}" \
  --project="${PROJECT_ID}" \
  --location="${REGION}" \
  --schedule="${SCHEDULE}" \
  --time-zone="America/New_York" \
  --uri="${URI}" \
  --http-method=POST \
  --oauth-service-account-email="${SA}" \
  --oauth-token-scope="https://www.googleapis.com/auth/cloud-platform"

echo "Scheduler ${JOB_NAME} configured: ${SCHEDULE}"
