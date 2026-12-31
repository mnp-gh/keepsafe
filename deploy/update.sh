#!/bin/sh
# Deploys the Gateway's newest image, but only once cosign has verified that
# this repo's workflow on main built it, and rolls back if it doesn't turn
# healthy. Run from cron every 5 minutes; see docs/setup.md, "Home lab".
# Logs go to the journal: journalctl -t obsignet-update
set -u

IMAGE=ghcr.io/mnp-gh/obsignet
# The repo was mnp-gh/keepsafe until #185; images built just before the
# rename carry that name, so both are accepted for now.
IDENTITY='^https://github[.]com/mnp-gh/(obsignet|keepsafe)/[.]github/workflows/release[.]yml@refs/heads/main$'
ISSUER=https://token.actions.githubusercontent.com
SERVICE=obsignet
COSIGN=ghcr.io/sigstore/cosign/cosign:v3.1.6@sha256:7d08ec40d6f6fd9ced81a498c367ee6d4dd90d73218f58a791f78661bdbef769

cd "$(dirname "$0")" || exit 1
# A run still going (cosign, or waiting for healthy) makes this one a no-op.
exec 9>update.lock
flock -n 9 || exit 0
log() { logger -t obsignet-update -s "$*"; }
fail() {
	log "not deployed: $*"
	exit 1
}
up() { docker compose --env-file .env --env-file image.env up -d "$SERVICE" 2>&1; }

# The first digest printed is the image index's, the one CI attested.
digest=$(docker buildx imagetools inspect "$IMAGE:main" --format '{{json .Manifest}}' 2>&1 |
	grep -m1 -o 'sha256:[0-9a-f]\{64\}') || fail "can't resolve $IMAGE:main"
pinned="OBSIGNET_IMAGE=$IMAGE@$digest"
previous=$(cat image.env 2>/dev/null)
[ "$previous" = "$pinned" ] && exit 0
# A digest that already failed its health check waits for the next one.
[ "$(cat failed.env 2>/dev/null)" = "$pinned" ] && exit 0

out=$(docker run --rm "$COSIGN" verify-attestation --type slsaprovenance1 \
	--certificate-identity-regexp "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
	"$IMAGE@$digest" 2>&1 >/dev/null) || fail "$IMAGE@$digest failed verification: $out"

echo "$pinned" >image.env
if ! out=$(up); then
	echo "$previous" >image.env # so the next run tries again
	fail "compose up $IMAGE@$digest: $out"
fi

# Up to 60 s for Docker's healthcheck (obsignet health) to pass.
for _ in $(seq 30); do
	[ "$(docker inspect -f '{{.State.Health.Status}}' "$SERVICE" 2>/dev/null)" = healthy ] &&
		log "verified and deployed $IMAGE@$digest" && exit 0
	sleep 2
done
echo "$pinned" >failed.env
[ -n "$previous" ] || fail "$IMAGE@$digest isn't healthy, and there's no earlier image to roll back to"
echo "$previous" >image.env
out=$(up) || fail "$IMAGE@$digest isn't healthy, and rolling back failed: $out"
fail "$IMAGE@$digest isn't healthy; rolled back to ${previous#OBSIGNET_IMAGE=}"
