#!/bin/sh
# Offline checks for the OpenWrt packaging: shell syntax, JSON validity, and
# pure-Go builds of mimoxd, mimoxctl mimox-gateway and mimox-netexec for the first supported targets with
# their sizes. Needs only sh, python3 and go; builds into a temporary
# directory that is removed afterwards.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
status=0

for script in "$here/files/mimox.init" "$here/install-fresh.sh" "$here/upgrade.sh" "$here/install-native.sh" "$here/preflight.sh" "$here/files/mimox.rpcd" "$here/files/mimox-gateway-cleanup" "$here/files/mimox.hotplug" "$here/check.sh"; do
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
python3 - "$here/files/luci-app-mimox.json" "$here/files/mimox.rpcd" "$here/files/luci-common.js" <<'PY' || status=1
import json, re, sys
acl = json.load(open(sys.argv[1], encoding="utf-8"))
granted = {m for group in acl.values() for mode in ("read", "write")
           for m in group.get(mode, {}).get("ubus", {}).get("mimox", [])}
bridge = open(sys.argv[2], encoding="utf-8").read()
listed = set(re.findall(r'^\t\t"(\w+)":', bridge, re.M))
if granted != listed:
    sys.exit("ACL and bridge methods differ: %s" % sorted(granted ^ listed))
view = open(sys.argv[3], encoding="utf-8").read()
missing = listed - set(re.findall(r"(?:method: |method\(|about\()'(\w+)'", view))
if missing:
    sys.exit("missing LuCI bindings: %s" % sorted(missing))
print("acl ok: %d methods" % len(granted))
PY

python3 "$here/rpcd_test.py" || status=1

# The LuCI pages are Chinese with an English table in common.js and one for
# the panel's own texts: each Chinese text needs an entry its page can see,
# and each entry a use.
python3 - "$here/files" <<'PY' || status=1
import re, sys
def read(name, start=None):
    page = open("%s/luci-%s.js" % (sys.argv[1], name), encoding="utf-8").read()
    table, code = page.split(start, 1)[1].split("// End of the language table.", 1) if start else ("", page)
    keys = re.findall(r"^\t'([^']+)': ['\"]", table, re.M)
    texts = re.findall(r"'([^'\n]*)'", re.sub(r"^\s*//.*", "", code, flags=re.M))
    return keys, {t for t in texts if re.search("[\u4e00-\u9fff]", t)}
shared, common = read("common", "var en = {")
own, panel = read("panel", "mx.strings({")
_, simple = read("status")
more, widgets = read("workspace", "var en = {")
shared += more
common |= widgets
keys = shared + own
wrong = (common | simple) - set(shared) | panel - set(keys) | set(keys) - common - simple - panel
if wrong or len(keys) != len(set(keys)):
    sys.exit("LuCI language tables differ from the pages: %s" % sorted(wrong))
print("language tables ok: %d shared texts, %d of the panel" % (len(shared), len(own)))
PY

# The globe's land and region rules come from the app's Dart source. A
# Windows checkout may have CRLF line ends.
if [ "$(python3 "$here/earth_data.py")" = "$(tr -d '\r' < "$here/files/luci-earth.js")" ]; then
	echo "globe data ok"
else
	echo "luci-earth.js differs from lib/ui/earth: run earth_data.py" >&2
	status=1
fi

# Every LuCI file is installed under the name its users ask for.
for file in common.js workspace.js formats.js qr.js status.js panel.js globe.js earth.js mimox.css panel.css; do
	grep -q "files/luci-$file \$(1)/www/luci-static/resources/view/mimox/$file\$" "$here/luci-app-mimox/Makefile" || {
		echo "luci-app-mimox does not install luci-$file" >&2
		status=1
	}
done

# Backups stage in the root-only /var/run/mimox/backup, never world-writable
# /tmp, and the LuCI file ACL opens only the transfers the bridge names there.
python3 - "$here/files/luci-app-mimox.json" "$here/files/mimox.rpcd" "$here/luci-app-mimox/Makefile" <<'PY' || status=1
import json, sys
acl = json.load(open(sys.argv[1], encoding="utf-8"))
files = {path for group in acl.values() for mode in ("read", "write")
         for path in group.get(mode, {}).get("file", {})}
bridge = open(sys.argv[2], encoding="utf-8").read()
want = "/var/run/mimox/backup/transfer." + "[A-Za-z0-9]" * 6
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
	for file in common status panel globe earth workspace formats qr; do
		node --check "$here/files/luci-$file.js" && echo "node --check ok: luci-$file.js" || status=1
	done
	node "$here/panel_test.js" || status=1
fi

out=$(mktemp -d)
trap 'rm -f "$out"/mimox*-*; rmdir "$out"' EXIT
# SDK builders provide an offline Go vendor tree.
mod=readonly
if [ -f "$root/controlplane/vendor/modules.txt" ]; then mod=vendor; fi
for arch in amd64 arm64; do
	for cmd in mimoxd mimoxctl mimox-gateway mimox-netexec; do
		(cd "$root/controlplane" && CGO_ENABLED=0 GOOS=linux GOARCH=$arch \
			go build -tags mimox_openwrt -mod="$mod" -trimpath -ldflags '-s -w' -o "$out/$cmd-$arch" "./cmd/$cmd") || { status=1; continue; }
		size=$(wc -c <"$out/$cmd-$arch" | tr -d ' ')
		echo "linux/$arch $cmd: $size bytes"
	done
done

exit "$status"
