#!/bin/sh
# Installs (or repairs) the Ask Chief bridge from this folder: checks Docker,
# gives ./config to the bridge's own user, opens the configuration screen to
# choose your database and what Ask Chief may read, starts the bridge and waits
# until it is connected. Safe to run again.
#
#   ./install.sh                          the configuration screen (interactive)
#   ./install.sh --selection FILE         apply a selection file instead (unattended;
#                                         passwords come from environment variables
#                                         the file names, passed into the container)
#   ./install.sh --skip-configure         keep the current configuration; (re)start
#
# Source and documentation: https://github.com/lateralus-ai/askchief-local
set -eu

cd "$(dirname "$0")"
PORT="${ASKCHIEF_CONFIGURE_PORT:-8765}"
SELECTION=""
SKIP=""
while [ $# -gt 0 ]; do
  case "$1" in
    --selection) SELECTION="${2:?--selection needs a file}"; shift 2 ;;
    --skip-configure) SKIP=1; shift ;;
    -h|--help) sed -n '2,14p' "$0"; exit 0 ;;
    *) echo "unknown option: $1 (see --help)" >&2; exit 2 ;;
  esac
done

say() { printf '\n== %s\n' "$*"; }
die() { printf '\nError: %s\n' "$*" >&2; exit 1; }

say "Checking Docker"
command -v docker >/dev/null 2>&1 || die "Docker is not installed (https://docs.docker.com/engine/install/)."
docker compose version >/dev/null 2>&1 || die "Docker Compose v2 is missing ('docker compose version' failed)."
docker info >/dev/null 2>&1 || die "Docker isn't running, or this user can't use it (try: sudo ./install.sh)."

# ./config belongs to the bridge's user (65532, mode 0700) after the first
# run, so this user may not be able to look inside it: everything touching it
# goes through sudo (chosen first) when not root.
SUDO=""
if [ "$(id -u)" -ne 0 ]; then
  if command -v sudo >/dev/null 2>&1; then SUDO="sudo"; else die "run as root (the config folder must belong to user 65532)"; fi
fi

$SUDO test -f config/config.json || die "config/config.json is missing: run this from the folder you downloaded from Ask Chief's Connectors page."

say "Giving ./config to the bridge's own user (65532)"
$SUDO chown -R 65532:65532 config
$SUDO chmod 700 config
$SUDO chmod 600 config/config.json

say "Building the bridge (from its open-source code)"
docker compose build askchief-bridge

if [ -z "$SKIP" ]; then
  if [ -n "$SELECTION" ]; then
    say "Applying $SELECTION"
    [ -f "$SELECTION" ] || die "no such file: $SELECTION"
    $SUDO cp "$SELECTION" config/selection.json
    $SUDO chown 65532:65532 config/selection.json
    $SUDO chmod 600 config/selection.json
    # Every variable the file names is passed through to the container.
    ENVS=$(grep -o '"[a-z_]*_password_env" *: *"[A-Za-z_][A-Za-z0-9_]*"' "$SELECTION" | sed 's/.*: *"\(.*\)"/\1/' | sort -u)
    set --
    for v in $ENVS; do set -- "$@" -e "$v"; done
    docker compose run --rm "$@" configure \
      configure --config /config/config.json --selection /config/selection.json
    $SUDO rm -f config/selection.json
  else
    say "Opening the configuration screen"
    cat <<MSG
The screen is served on this server at 127.0.0.1:$PORT only. Open the address
printed below in a browser ON THIS SERVER. On a server without a desktop,
forward the port from your computer first and open the same address there:

    ssh -L $PORT:127.0.0.1:$PORT <you>@<this server>

Choose your database and what Ask Chief may read, Apply, then Done.
MSG
    docker compose run --rm --service-ports configure
  fi
fi

say "Starting the bridge"
docker compose up -d askchief-bridge

say "Waiting for it to connect to Ask Chief"
i=0
while [ $i -lt 40 ]; do
  if docker compose exec -T askchief-bridge /askchief-bridge status --config /config/config.json >/tmp/askchief-bridge-status.$$ 2>&1; then
    cat /tmp/askchief-bridge-status.$$; rm -f /tmp/askchief-bridge-status.$$
    say "Done. The bridge is connected; you'll see it on Ask Chief's Connectors page."
    exit 0
  fi
  i=$((i + 1)); sleep 3
done
cat /tmp/askchief-bridge-status.$$ 2>/dev/null; rm -f /tmp/askchief-bridge-status.$$
echo
docker compose logs --tail 30 askchief-bridge || true
die "the bridge didn't connect within 2 minutes (its log is above)."
