#!/usr/bin/env bash
# Sign release tarballs for the in-panel updater and write .sha256 files for the installer.
#   scripts/sign-release.sh .kite-panel/release-key.pem dist/kitepanel_linux_*.tar.gz
# Create a key once:   openssl genpkey -algorithm ed25519 -out .kite-panel/release-key.pem   (keep it secret)
# Public key for builds: openssl pkey -in .kite-panel/release-key.pem -pubout -outform DER | tail -c 32 | base64
#   then: make release PUBKEY=<that base64>
set -euo pipefail
KEY="$1"; shift
for f in "$@"; do
  openssl pkeyutl -sign -inkey "$KEY" -rawin -in "$f" | base64 -w0 > "$f.sig"
  sha256sum "$f" | awk '{print $1}' > "$f.sha256"
  echo "signed $f"
done
