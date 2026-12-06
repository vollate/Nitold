#!/bin/sh
set -eu
# Import the host login without letting the agent modify the host's agy state.
# agy can refresh/atomically replace its own token in the persistent private HOME.
umask 077
state="$HOME/.gemini/antigravity-cli"
mkdir -p "$state"
import_if_changed() {
    src=$1 dest=$2 marker=$3
    fingerprint=$(sha256sum "$src" | cut -d' ' -f1)
    if [ ! -s "$dest" ] || [ "$(cat "$marker" 2>/dev/null || :)" != "$fingerprint" ]; then
        tmp=$(mktemp "$dest.XXXXXXXX")
        cp "$src" "$tmp"
        mv "$tmp" "$dest"
        printf '%s\n' "$fingerprint" > "$marker"
    fi
}
import_if_changed /run/agy/host-token "$state/antigravity-oauth-token" "$state/.host-token-sha256"
pi_dir="$HOME/.pi/agent"
mkdir -p "$pi_dir"
for name in auth.json models-store.json; do
    if [ -s "/run/agy/pi-$name" ]; then
        import_if_changed "/run/agy/pi-$name" "$pi_dir/$name" "$pi_dir/.host-$name-sha256"
    fi
done
# Use the image's pinned adapter rather than resolving pi-acp via npx at runtime.
mkdir -p "$HOME/.acpx"
if [ ! -e "$HOME/.acpx/config.json" ]; then
    printf '%s\n' '{"agents":{"pi":{"argv":["/usr/local/bin/pi-acp"]}}}' > "$HOME/.acpx/config.json"
fi
case "${1:-}" in
    --nvim) shift; exec nvim "$@" ;;
    --pi) shift; exec pi "$@" ;;
    --acpx) shift; exec acpx "$@" ;;
esac
exec agy --dangerously-skip-permissions "$@"
