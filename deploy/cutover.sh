#!/bin/sh
# One-off move from the keepsafe deploy to the obsignet one (#185). Run it
# once, as the deploy user, from a new directory holding this repo's
# compose.yml, update.sh and this script:
#
#   ./cutover.sh /path/to/old/keepsafe/dir
#
# It stops the old Gateway and its sidecar, copies the keepsafe-data volume
# into obsignet-data and checks the copy, takes the old directory's .env, and
# starts the new Gateway through update.sh. keepsafe-data is kept: remove it
# yourself once the new Gateway Unlocks. Afterwards, point your crontab at
# this directory's update.sh and the tunnel at http://obsignet:8080.
set -eu

old=${1:?usage: ./cutover.sh /path/to/old/keepsafe/dir}
cd "$(dirname "$0")"
[ -f "$old/compose.yml" ] || { echo "no compose.yml in $old" >&2; exit 1; }
[ -f compose.yml ] && [ -f update.sh ] || { echo "run this beside the new compose.yml and update.sh" >&2; exit 1; }
if docker volume inspect obsignet-data >/dev/null 2>&1; then
	echo "obsignet-data already exists; remove it first if a past run stopped part-way" >&2
	exit 1
fi
[ -f .env ] || cp "$old/.env" .env
# A deploy from before the rclone sidecar has no rc password yet.
grep -q '^RCLONE_RC_PASS=' .env || echo "RCLONE_RC_PASS=$(openssl rand -hex 24)" >>.env

echo "Stopping the old Gateway (keepsafe-data is kept)…"
(cd "$old" && docker compose --env-file .env --env-file image.env down)

echo "Copying keepsafe-data into obsignet-data…"
docker volume create obsignet-data >/dev/null
docker run --rm -v keepsafe-data:/from:ro -v obsignet-data:/to busybox sh -c 'cp -a /from/. /to/ && diff -r /from /to'
echo "Copy matches."

if ! ./update.sh; then
	echo "The new Gateway didn't start. To go back: cd $old && docker compose --env-file .env --env-file image.env up -d" >&2
	exit 1
fi
echo "Done. Now: point your crontab at $PWD/update.sh, point the tunnel at http://obsignet:8080, then Unlock."
