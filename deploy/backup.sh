#!/bin/bash
# Backs up the keepsafe-data volume to its own R2 bucket and keeps the newest
# 7. Run from your own crontab nightly; see docs/setup.md, "Backups".
# `backup.sh restore <name>` puts one back into an empty volume.
# Logs go to the journal: journalctl -t keepsafe-backup
#
# Left out: cache/ (rebuilt from storage), control.sock, and the Unlock Keys
# and passkey record, so a backup holds nothing tied to the Recovery Phrases.
# After a restore, `keepsafe unlock-key rotate` makes new Unlock Keys.
set -uo pipefail

# KEY_ID, SECRET, ACCOUNT_ID and BUCKET for an R2 key scoped to that bucket alone.
CREDENTIALS=${KEEPSAFE_BACKUP_ENV:-$HOME/.config/keepsafe-backup.env}
KEEP=7
VOLUME=keepsafe-data
BUSYBOX=busybox:1.37@sha256:5b0da975d434fb4475a57a353c505122dffbe8b066b7414a3a4391e20bc41028
RCLONE=rclone/rclone:1.76.1@sha256:62dae32d3bf7a5d665b6bdb184ae8a154f94a4ef3481de0172d9f25768166134

log() { logger -t keepsafe-backup -s "$*"; }
fail() {
	log "failed: $*"
	exit 1
}

[ "$(stat -c %a "$CREDENTIALS" 2>/dev/null)" = 600 ] || fail "$CREDENTIALS must exist with mode 600"
# shellcheck source=/dev/null
. "$CREDENTIALS"
export RCLONE_CONFIG_R2_TYPE=s3 RCLONE_CONFIG_R2_PROVIDER=Cloudflare \
	RCLONE_CONFIG_R2_ACCESS_KEY_ID="$KEY_ID" RCLONE_CONFIG_R2_SECRET_ACCESS_KEY="$SECRET" \
	RCLONE_CONFIG_R2_ENDPOINT="https://$ACCOUNT_ID.r2.cloudflarestorage.com" \
	RCLONE_CONFIG_R2_NO_CHECK_BUCKET=true
rclone() {
	docker run --rm -i -e RCLONE_CONFIG_R2_TYPE -e RCLONE_CONFIG_R2_PROVIDER \
		-e RCLONE_CONFIG_R2_ACCESS_KEY_ID -e RCLONE_CONFIG_R2_SECRET_ACCESS_KEY \
		-e RCLONE_CONFIG_R2_ENDPOINT -e RCLONE_CONFIG_R2_NO_CHECK_BUCKET "$RCLONE" -q "$@"
}

if [ "${1:-}" = restore ]; then
	name=${2:?usage: backup.sh restore keepsafe-<time>.tar}
	docker run --rm -v "$VOLUME:/data" "$BUSYBOX" sh -c '[ -z "$(ls -A /data)" ]' ||
		fail "the $VOLUME volume isn't empty; restore only into a new one"
	rclone cat "r2:$BUCKET/$name" |
		docker run --rm -i --network none -v "$VOLUME:/data" "$BUSYBOX" \
			sh -c 'tar -xf - -C /data && chown -R 65532:65532 /data && chmod 700 /data' ||
		fail "restoring $name"
	log "restored $name into $VOLUME"
	exit 0
fi

# Staged Chunks are already encrypted, so a plain tar: compressing gains nothing.
# 32 MiB parts allow a stream of up to 320 GB.
name=keepsafe-$(date -u +%Y-%m-%dT%H%M%SZ).tar
out=$(docker run --rm --user 65532:65532 --network none -v "$VOLUME:/data:ro" -w /data "$BUSYBOX" \
	sh -c 'ls -A | grep -vxE "cache|control\.sock|unlock-key|unlock-key-b|unlock-passkey" | xargs tar -cf -' |
	rclone rcat --s3-chunk-size 32M "r2:$BUCKET/$name" 2>&1) || {
	rclone deletefile "r2:$BUCKET/$name" >/dev/null 2>&1
	fail "$name: $out"
}

# The newest $KEEP stay; names sort by time.
old=$(rclone lsf --files-only --include 'keepsafe-*.tar' "r2:$BUCKET") || fail "can't list $BUCKET"
for each in $(echo "$old" | sort -r | tail -n +$((KEEP + 1))); do
	rclone deletefile "r2:$BUCKET/$each" || log "couldn't delete $each"
done
log "backed up $VOLUME to $BUCKET/$name"
