#!/bin/sh
# Build an installable Cloudflare Tunnel plugin folder for one architecture.
#
#   ./build.sh [arm64|amd64]        -> dist/<arch>/   then: kiri plugin install dist/<arch>
#
# The folder holds the manifest, a FROM-scratch Dockerfile, the connector
# (this folder's Go program), cloudflared from Cloudflare's GitHub release
# (checked against the SHA-256 Cloudflare publishes) and a CA bundle. Kiri
# builds it with no network at install time.
set -eu
ARCH="${1:-arm64}"
CLOUDFLARED_VERSION="2026.10.5"
case "$ARCH" in
  arm64) SUM="72e0d05a67e09da87cf495e409a28c3cc5994dd23fc66a982eebea6a55923b7d" ;;
  amd64) SUM="e1bc0cf084fd9e590554fe769a86b1db46701c3f847a43d902f7b974a4e16298" ;;
  *) echo "arch must be arm64 or amd64" >&2; exit 2 ;;
esac
HERE="$(cd "$(dirname "$0")" && pwd)"
OUT="$HERE/dist/$ARCH"
CACHE="$HERE/dist/cache"
mkdir -p "$OUT" "$CACHE"

BIN="$CACHE/cloudflared-$CLOUDFLARED_VERSION-linux-$ARCH"
if [ ! -f "$BIN" ]; then
  curl -fsSL -o "$BIN.part" "https://github.com/cloudflare/cloudflared/releases/download/$CLOUDFLARED_VERSION/cloudflared-linux-$ARCH"
  mv "$BIN.part" "$BIN"
fi
echo "$SUM  $BIN" | shasum -a 256 -c - >/dev/null || { echo "cloudflared checksum mismatch" >&2; rm -f "$BIN"; exit 1; }

(cd "$HERE/connector" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags="-s -w" -o "$OUT/connector" .)
install -m 0755 "$BIN" "$OUT/cloudflared"
CA="${CA_BUNDLE:-/etc/ssl/cert.pem}"
[ -f "$CA" ] || CA=/etc/ssl/certs/ca-certificates.crt
install -m 0644 "$CA" "$OUT/ca-certificates.crt"
cp "$HERE/kiri-plugin.toml" "$HERE/Dockerfile" "$HERE/mark.svg" "$HERE/preview.svg" "$OUT/"
echo "$OUT"
