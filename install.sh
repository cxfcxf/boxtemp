#!/bin/sh
# Install or update boxtemp from the latest release: the program and its systemd service.
# It does not start or restart the service, and it never touches /etc/boxtemp.json.
set -eu
[ "$(id -u)" = 0 ] || { echo "run this as root" >&2; exit 1; }
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "no build for $(uname -m)" >&2; exit 1 ;;
esac
url=https://github.com/cxfcxf/boxtemp/releases/latest/download
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
for f in "boxtemp-linux-$arch" boxtemp.service SHA256SUMS; do
  curl -fsSL --retry 3 -o "$f" "$url/$f"
done
sha256sum -c --ignore-missing --strict SHA256SUMS
[ "$(grep -cE " (boxtemp-linux-$arch|boxtemp.service)\$" SHA256SUMS)" = 2 ] || { echo "checksums are incomplete" >&2; exit 1; }
install -m 755 "boxtemp-linux-$arch" /usr/local/bin/boxtemp
install -m 644 boxtemp.service /etc/systemd/system/boxtemp.service
systemctl daemon-reload
echo "installed boxtemp $(/usr/local/bin/boxtemp version)"
echo "start it with: systemctl enable --now boxtemp   (after an update: systemctl restart boxtemp)"
