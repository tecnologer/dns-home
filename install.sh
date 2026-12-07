#!/bin/sh
# Install dns-home as a service that starts on boot:
#   curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh
#   flags after "sh -s --" go to "dns-home install", e.g. ... | sudo sh -s -- --proxy-addr :8000
set -eu

REPO=tecnologer/dns-home

case "$(uname -m)" in
  aarch64 | arm64) ARCH=arm64 ;;
  armv6l | armv7l) ARCH=arm ;;
  x86_64) ARCH=amd64 ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [ "$(id -u)" -ne 0 ]; then
  echo "run as root: curl -fsSL https://raw.githubusercontent.com/$REPO/main/install.sh | sudo sh" >&2
  exit 1
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
cd "$TMP"

BASE="https://github.com/$REPO/releases/latest/download"
ASSET="dns-home-linux-$ARCH"

echo "downloading $ASSET..."
curl -fsSLO "$BASE/$ASSET"
curl -fsSLO "$BASE/checksums.txt"
grep " $ASSET\$" checksums.txt | sha256sum -c -

chmod +x "$ASSET"
"./$ASSET" install "$@"
