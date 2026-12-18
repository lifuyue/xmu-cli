#!/bin/sh
# Install on a systemd host. No external downloads or automatic account transfers.
set -eu
umask 077
test "$(id -u)" = 0 || { echo 'Run as root' >&2; exit 1; }
cd "$(dirname "$0")"
command -v systemd-creds >/dev/null
command -v systemctl >/dev/null
test -d /run/systemd/system
test -s ./xmucli
test -s ./server.sha256
sha256sum -c server.sha256
root=/opt/xmucli
state=/var/lib/xmucli
conf=/etc/xmucli
if [ ! -f "$root/.installed" ]; then
  for path in "$root" "$state" "$conf" /usr/local/sbin/xmucli-admin /etc/systemd/system/xmucli.service; do
    if [ -e "$path" ] || [ -L "$path" ]; then echo "Existing path: $path" >&2; exit 1; fi
  done
  if getent passwd xmucli >/dev/null || getent group xmucli >/dev/null; then echo "Reserved account already exists" >&2; exit 1; fi
  install -d -m 0755 "$root"
  touch "$root/.installed"
fi
if ! getent passwd xmucli >/dev/null; then
  useradd --system --user-group --home-dir "$state" --no-create-home --shell /usr/sbin/nologin xmucli
fi
test "$(getent passwd xmucli | cut -d: -f6)" = "$state"
install -d -o xmucli -g xmucli -m 0700 "$state"
install -d -m 0700 "$conf"
if [ ! -f "$conf/vault.cred" ]; then
  test ! -f "$state/config.json" || { echo 'Existing state lacks its vault key. Restore it before starting.' >&2; exit 1; }
  dd if=/dev/urandom bs=32 count=1 status=none | systemd-creds encrypt --with-key=host --name=xmucli.key - "$conf/vault.cred.new"
  chmod 0600 "$conf/vault.cred.new"
  mv "$conf/vault.cred.new" "$conf/vault.cred"
fi
test "$(systemd-creds decrypt --name=xmucli.key "$conf/vault.cred" - | wc -c)" -eq 32
id=$(sha256sum ./xmucli | cut -d' ' -f1)
dest="$root/releases/$id"
install -d -m 0755 "$root/releases" "$dest"
install -m 0755 ./xmucli "$dest/xmucli"
install -m 0755 ./xmucli-admin "$dest/xmucli-admin"
install -m 0644 ./xmucli.service "$dest/xmucli.service"
if [ -L "$root/current" ] && [ "$(readlink "$root/current")" != "$dest" ]; then
  ln -sfn "$(readlink "$root/current")" "$root/previous"
fi
ln -sfn "$dest" "$root/new"
mv -Tf "$root/new" "$root/current"
ln -sfn "$root/current/xmucli-admin" /usr/local/sbin/xmucli-admin
install -m 0644 "$dest/xmucli.service" /etc/systemd/system/xmucli.service
systemctl daemon-reload
systemd-analyze verify /etc/systemd/system/xmucli.service
/usr/local/sbin/xmucli-admin version
if [ -f "$state/config.json" ]; then
  systemctl restart xmucli.service
else
  echo 'Ready to pair. Run sign server setup, sign server sync --yes, then systemctl enable --now xmucli.service.'
fi
