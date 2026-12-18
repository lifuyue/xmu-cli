#!/bin/sh
# Usage: deploy/package.sh /path/to/linux/xmucli /tmp/xmucli-deploy.tar.gz
set -eu
umask 077
test "$#" -eq 2
d=$(mktemp -d)
trap 'for name in xmucli xmucli-admin xmucli.service install.sh server.sha256; do if [ -f "$d/$name" ]; then unlink "$d/$name"; fi; done; rmdir "$d"' EXIT
cp "$1" "$d/xmucli"
base=$(dirname "$0")
cp "$base/install.sh" "$base/xmucli-admin" "$base/xmucli.service" "$d"
(cd "$d" && shasum -a 256 xmucli xmucli-admin xmucli.service install.sh > server.sha256)
python3 - "$d" "$2" <<'PACK'
import os, sys, tarfile
with tarfile.open(sys.argv[2], "w:gz", format=tarfile.USTAR_FORMAT) as archive:
    for name in ("xmucli", "xmucli-admin", "xmucli.service", "install.sh", "server.sha256"):
        archive.add(os.path.join(sys.argv[1], name), arcname=name, recursive=False)
PACK
