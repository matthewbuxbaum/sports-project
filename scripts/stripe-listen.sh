#!/usr/bin/env bash
# Forward Stripe webhook events to local server for development.
# Requires `stripe login` to have been run once.
set -euo pipefail

PORT="${PORT:-8080}"
echo "Forwarding Stripe events to http://localhost:${PORT}/api/webhooks/stripe"
exec stripe listen \
  --events checkout.session.completed,invoice.paid,customer.subscription.deleted,charge.refunded,charge.dispute.created \
  --forward-to "http://localhost:${PORT}/api/webhooks/stripe"
