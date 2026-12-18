#!/bin/sh
# Offline checks for the OpenWrt packaging: shell syntax, JSON validity, and
# pure-Go builds of mimoxd, mimoxctl and mimox-gateway for the first supported targets with
# their sizes. Needs only sh, python3 and go; builds into a temporary
# directory that is removed afterwards.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
status=0

for script in "$here/files/mimox.init" "$here/files/mimox.rpcd" "$here/files/mimox-gateway-cleanup" "$here/files/mimox.hotplug" "$here/check.sh"; do
	if sh -n "$script"; then
		echo "sh -n ok: ${script#"$root"/}"
	else
		status=1
	fi
done

for json in "$here/files/luci-app-mimox.json" "$here/files/luci-menu.json"; do
	if python3 -c 'import json, sys; json.load(open(sys.argv[1], encoding="utf-8"))' "$json"; then
		echo "json ok: ${json#"$root"/}"
	else
		echo "invalid JSON: $json" >&2
		status=1
	fi
done

# Every ubus method granted by the ACL must exist in the bridge, and back.
python3 - "$here/files/luci-app-mimox.json" "$here/files/mimox.rpcd" "$here/files/luci-status.js" <<'PY' || status=1
import json, re, sys
acl = json.load(open(sys.argv[1], encoding="utf-8"))
granted = {m for group in acl.values() for mode in ("read", "write")
           for m in group.get(mode, {}).get("ubus", {}).get("mimox", [])}
bridge = open(sys.argv[2], encoding="utf-8").read()
listed = set(re.findall(r'^\t\t"(\w+)":', bridge, re.M))
if granted != listed:
    sys.exit("ACL and bridge methods differ: %s" % sorted(granted ^ listed))
view = open(sys.argv[3], encoding="utf-8").read()
missing = listed - set(re.findall(r"(?:method: |method\()'(\w+)'", view))
if missing:
    sys.exit("missing LuCI bindings: %s" % sorted(missing))
print("acl ok: %d methods" % len(granted))
PY

# The LuCI page is Chinese with an English table: each Chinese text needs an
# entry, and each entry a use.
python3 - "$here/files/luci-status.js" <<'PY' || status=1
import re, sys
view = open(sys.argv[1], encoding="utf-8").read()
table, code = view.split("var en = {", 1)[1].split("// End of the language table.", 1)
keys = re.findall(r"^\t'([^']+)': ['\"]", table, re.M)
used = {t for t in re.findall(r"'([^'\n]*)'", re.sub(r"^\s*//.*", "", code, flags=re.M)) if re.search("[\u4e00-\u9fff]", t)}
if len(keys) != len(set(keys)) or set(keys) != used:
    sys.exit("LuCI language table differs from the page: %s" % sorted(set(keys) ^ used))
print("language table ok: %d texts" % len(keys))
PY

# Backups stage in the root-only /var/run/mimox/backup, never world-writable
# /tmp, and the LuCI file ACL names that one file only.
python3 - "$here/files/luci-app-mimox.json" "$here/files/mimox.rpcd" "$here/luci-app-mimox/Makefile" <<'PY' || status=1
import json, sys
acl = json.load(open(sys.argv[1], encoding="utf-8"))
files = {path for group in acl.values() for mode in ("read", "write")
         for path in group.get(mode, {}).get("file", {})}
bridge = open(sys.argv[2], encoding="utf-8").read()
want = "/var/run/mimox/backup/backup.mimoxbak"
if files != {want}:
    sys.exit("backup file ACL is %s, want only %s" % (sorted(files), want))
if "/tmp/mimox-backup" in bridge or "BACKUP_DIR=$RUN_DIR/backup" not in bridge or "RUN_DIR=/var/run/mimox" not in bridge:
    sys.exit("mimox.rpcd must stage backups in /var/run/mimox/backup")
makefile = open(sys.argv[3], encoding="utf-8").read()
postrm = makefile.split("define Package/luci-app-mimox/postrm", 1)[-1].split("endef", 1)[0]
if ("/tmp/mimox-backup" in makefile or "run=/var/run/mimox" not in postrm
        or "backup=$$run/backup" not in postrm or "[ ! -L" not in postrm):
    sys.exit("luci-app-mimox postrm must remove only /var/run/mimox/backup, after symlink checks")
print("backup path ok: %s" % want)
PY

if command -v node >/dev/null 2>&1; then
	node --check "$here/files/luci-status.js" && echo "node --check ok: luci-status.js" || status=1
fi

out=$(mktemp -d)
trap 'rm -f "$out"/mimox*-*; rmdir "$out"' EXIT
for arch in amd64 arm64; do
	for cmd in mimoxd mimoxctl mimox-gateway; do
		(cd "$root/controlplane" && CGO_ENABLED=0 GOOS=linux GOARCH=$arch \
			go build -mod=readonly -trimpath -ldflags '-s -w' -o "$out/$cmd-$arch" "./cmd/$cmd") || { status=1; continue; }
		size=$(wc -c <"$out/$cmd-$arch" | tr -d ' ')
		echo "linux/$arch $cmd: $size bytes"
	done
done

exit "$status"
