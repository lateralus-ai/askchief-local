#!/bin/sh
# Tests install.sh as it runs on a server: an unprivileged user with sudo,
# installing, then running it again once ./config belongs to the bridge's user
# (65532, mode 0700). Docker is faked; sudo and chown are real. CI runs it.
set -eu
[ "$(id -u)" -ne 0 ] || { echo "run as a non-root user who can sudo" >&2; exit 2; }
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'sudo rm -rf "$work"' EXIT
cp "$here/install.sh" "$here/docker-compose.yml" "$work/"
mkdir -p "$work/config" "$work/bin"
echo '{"relay_url":"https://relay.example","enrollment_token":"t","connections":[]}' > "$work/config/config.json"
cat > "$work/bin/docker" <<'FAKE'
#!/bin/sh
case "$*" in
  *"exec"*"status"*) echo "connected (last heartbeat 0s ago)" ;;
esac
exit 0
FAKE
chmod +x "$work/bin/docker"
export PATH="$work/bin:$PATH"

fail() { echo "FAIL: $*" >&2; exit 1; }

"$work/install.sh" --skip-configure >"$work/run1.log" 2>&1 || { cat "$work/run1.log"; fail "first install"; }
[ "$(sudo stat -c %u:%a "$work/config")" = "65532:700" ] || fail "config not handed to 65532 (0700)"
[ -r "$work/config/config.json" ] && fail "the test needs config/ unreadable by this user"

"$work/install.sh" --skip-configure >"$work/run2.log" 2>&1 || { cat "$work/run2.log"; fail "a repeat install"; }
grep -q "The bridge is connected" "$work/run2.log" || fail "repeat install didn't finish"

sudo rm -f "$work/config/config.json"
if "$work/install.sh" --skip-configure >"$work/run3.log" 2>&1; then fail "a missing config passed"; fi
grep -q "config/config.json is missing" "$work/run3.log" || { cat "$work/run3.log"; fail "missing config not reported"; }

echo "install.sh: first install, repeat install and missing config all behave"
