#!/bin/sh
# Deploys the Gateway's newest image, but only once cosign has verified that
# this repo's workflow on main built it. Run from cron every 5 minutes; see
# docs/setup.md, "Home lab". Logs go to the journal: journalctl -t keepsafe-update
set -u

IMAGE=ghcr.io/mnp-gh/keepsafe
IDENTITY=https://github.com/mnp-gh/keepsafe/.github/workflows/release.yml@refs/heads/main
ISSUER=https://token.actions.githubusercontent.com
SERVICE=keepsafe
COSIGN=ghcr.io/sigstore/cosign/cosign:v3.1.6@sha256:7d08ec40d6f6fd9ced81a498c367ee6d4dd90d73218f58a791f78661bdbef769

cd "$(dirname "$0")" || exit 1
log() { logger -t keepsafe-update -s "$*"; }
fail() {
	log "not deployed: $*"
	exit 1
}

# The first digest printed is the image index's, the one CI attested.
digest=$(docker buildx imagetools inspect "$IMAGE:main" --format '{{json .Manifest}}' 2>&1 |
	grep -m1 -o 'sha256:[0-9a-f]\{64\}') || fail "can't resolve $IMAGE:main"
pinned="KEEPSAFE_IMAGE=$IMAGE@$digest"
previous=$(cat image.env 2>/dev/null)
[ "$previous" = "$pinned" ] && exit 0

out=$(docker run --rm "$COSIGN" verify-attestation --type slsaprovenance1 \
	--certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
	"$IMAGE@$digest" 2>&1 >/dev/null) || fail "$IMAGE@$digest failed verification: $out"

echo "$pinned" >image.env
if ! out=$(docker compose --env-file .env --env-file image.env up -d "$SERVICE" 2>&1); then
	echo "$previous" >image.env # so the next run tries again
	fail "compose up $IMAGE@$digest: $out"
fi
log "verified and deployed $IMAGE@$digest"
