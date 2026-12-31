#!/usr/bin/env python3
"""Exercise rpcd argument validation, service identity and backup descriptors."""
import concurrent.futures, json, os, pathlib, re, subprocess, sys, tempfile, time

files = pathlib.Path(__file__).parent / "files"
failed = []

METHODS = ["rule_order", "library_order", "dns_query", "library_import", "override_save", "profile_update", "mode", "solo", "place", "locate", "try_xray"]
acl = json.loads((files / "luci-app-mimox.json").read_text(encoding="utf-8"))
for method in METHODS:
    granted = [(name, mode) for name, group in acl.items() for mode in ("read", "write")
               for m in group.get(mode, {}).get("ubus", {}).get("mimox", []) if m == method]
    if granted != [("luci-app-mimox-admin", "write")]:
        failed.append("%s is granted by %s, want Admin write only" % (method, granted))

# rpcd grants a list under the name of its section, and cgi-io asks for "read"
# on a download and "write" on an upload, of the endpoint and of the file.
backup = acl["luci-app-mimox-backup"]
for method in ("raw_full", "profile_source", "node_detail", "node_export", "override_content", "profile_yaml", "yaml_save", "dav_restore", "dav_upload"):
    if [name for name, group in acl.items() for mode in ("read", "write")
            if method in group.get(mode, {}).get("ubus", {}).get("mimox", [])] != ["luci-app-mimox-backup"]:
        failed.append("missing credential permission for " + method)
for mode, endpoint in (("read", "download"), ("write", "upload")):
    group = backup.get(mode, {})
    if group.get("cgi-io") != [endpoint] or list(group.get("file", {}).values()) != [[mode]]:
        failed.append("the backup role cannot %s a transfer" % endpoint)

# The part of jshn.sh the plugin uses; a boolean reads as 1 or 0 there too.
JSHN = r"""
uci() {
    case "$3" in
        mimox.main.run_user) printf %s "$TEST_USER" ;;
        mimox.main.data_dir) printf %s "$TEST_DIR" ;;
    esac
}
json_load() { eval "$(printf '%s' "$1" | python3 -c '
import json, shlex, sys
for k, v in json.load(sys.stdin).items():
    print("J_%s=%s" % (k, shlex.quote(str(int(v)) if isinstance(v, bool) else v)))')"; }
json_get_var() { eval "$1=\${J_$2-}"; }
json_init() { :; }
json_add_string() { ERROR=$2; }
json_dump() { printf '%s' "$ERROR" | python3 -c 'import json, sys; print(json.dumps({"error": sys.stdin.read()}))'; }
"""
# Prints its arguments, one per line.
CTL = """#!/bin/sh
printf '%s\\n' "$@" > "$0.args"
if [ "$CTL_FAILS" = late ]; then
    printf partial >&3
    touch "$0.ready"
    while [ ! -f "$0.release" ]; do sleep 0.1; done
    exit 1
fi
[ "$CTL_FAILS" = 1 ] && { echo 'node "Edge" is gone' >&2; exit 1; }
if [ "$5" = panel ] && [ "$6" = dns-query ]; then
    cat > "$0.stdin"
fi
if [ "$5" = backup ]; then
    case "$6" in
        export)
            if [ "$8" = --passphrase-stdin ]; then cat >&3; else printf plain >&3; fi ;;
        import) [ "$(cat <&3)" = "$(cat)" ] || exit 1 ;;
    esac
fi
echo '{"done":true}'
"""

NODE = {"profile": "3", "node": "12"}
PLACE = {"node": "12", "country": "JP", "city": "\u5927\u962a", "lat": "34.69", "lon": "135.5"}
# method, arguments, the mimoxctl command; None where it must refuse.
CASES = [
    ("dns_settings", {}, "panel dns-settings"),
    ("diagnostics", {}, "panel diagnostics"),
    ("raw_preview", {"id":"9223372036854775807"}, "panel raw-preview 9223372036854775807"),
    ("raw_full", {"id":"0"}, None),
    ("unpick", {"id":"../1"}, None),
    ("dns_probe", {"id":"4"}, "panel dns-probe 4"),
    ("select_path", {"id":"2","group":"GLOBAL","member":"HK A"}, ["panel","select-path","2","GLOBAL","HK A"]),
    ("unpin", {"id":"2","group":"Auto"}, "panel unpin 2 Auto"),
    ("close_one", {"connection":"--all"}, None),
    ("close_one", {"connection":"xyz"}, "panel close-one xyz"),
    ("dns_query", {"body": '{"name":"example.org","type":"A"}'}, "panel dns-query"),
    ("library_import", {"body": '{"content":"ss://test","pick":true}', "epoch":"2"}, "--epoch 2 panel library-import"),
    ("mode", {"mode":"direct"}, "session mode direct"),
    ("mode", {"mode":"--help"}, None),
    ("node_delete", {"id":"-1"}, None),
    ("profile_delete", {"id":"2","epoch":"3"}, "--epoch 3 profile delete 2"),
    ("solo", NODE, "profile solo 3 12"),
    ("solo", {**NODE, "node": "off"}, "profile solo 3 off"),
    ("solo", {**NODE, "node": "--help"}, None),
    ("solo", {"node": "12"}, None),
    ("solo", {**NODE, "node": "12\n--help"}, None),
    ("place", {"node": "12", "country": "auto"}, "node place 12 auto"),
    ("place", {"node": "12", "country": "US"}, "node place 12 US"),
    ("place", PLACE, "node place 12 JP \u5927\u962a 34.69 135.5"),
    ("place", {**PLACE, "city": "Sao Paulo; $(id) 'x'", "lat": "-23.5", "lon": "0"},
     ["node", "place", "12", "JP", "Sao Paulo; $(id) 'x'", "-23.5", "0"]),
    ("place", {**PLACE, "country": "Japan"}, None),
    ("place", {**PLACE, "lon": ""}, None),
    ("place", {**PLACE, "lat": "1e3"}, None),
    ("place", {**PLACE, "city": "a\nb"}, None),
    ("place", {**PLACE, "node": "0"}, None),
    ("locate", NODE, "node locate 3 12"),
    ("locate", {**NODE, "refresh": False}, "node locate 3 12"),
    ("locate", {**NODE, "refresh": True}, "node locate 3 12 --refresh"),
    ("locate", {**NODE, "profile": "live"}, None),
    ("try_xray", NODE, "node try-xray 3 12"),
    ("try_xray", {**NODE, "node": "12 13"}, None),
    ("primary", {"profile": "3", "group": "\u624b\u52a8 $(id)"}, ["profile", "primary", "3", "\u624b\u52a8 $(id)"]),
    ("primary", {"profile": "3", "group": ""}, None),
    ("primary", {"profile": "3", "group": "a\nb"}, None),
    ("primary", {"profile": "x", "group": "Main"}, None),
    ("solo_all", NODE, None),
    ("solo", {**NODE, "epoch": "0"}, "--epoch 0 profile solo 3 12"),
    ("refresh", {"profile": "3", "epoch": "7"}, "--epoch 7 profile refresh 3"),
    ("refresh", {"profile": "3", "epoch": ""}, "profile refresh 3"),
    ("refresh", {"profile": "3", "epoch": "7 --help"}, None),
]

with tempfile.TemporaryDirectory() as tmp:
    tmp = pathlib.Path(tmp)
    plugin, ctl, seen = tmp / "mimox", tmp / "mimoxctl", tmp / "mimoxctl.args"
    text = (files / "mimox.rpcd").read_text(encoding="utf-8")
    # The test never touches /var/run and does not need to be root.
    text = text.replace("RUN_DIR=/var/run/mimox", 'RUN_DIR="%s"' % tmp.as_posix())
    text = text.replace('root_dir "$RUN_DIR" 0755', ':')
    text = text.replace('root_dir "$BACKUP_DIR" 0700', 'mkdir -p "$BACKUP_DIR"')
    for old, new in ((". /usr/share/libubox/jshn.sh", '. "%s"' % (tmp / "jshn.sh").as_posix()),
                     ("MIMOXCTL=/usr/bin/mimoxctl", 'MIMOXCTL="%s"' % ctl.as_posix())):
        if text.count(old + "\n") != 1:
            sys.exit("mimox.rpcd has no single line %r" % old)
        text = text.replace(old + "\n", new + "\n")
    for path, body in ((plugin, text), (tmp / "jshn.sh", JSHN), (ctl, CTL)):
        path.write_bytes(body.encode())
        path.chmod(0o700)

    def call(method, args, ctl_fails="0", user="", directory=""):
        """The plugin's answer, and the arguments mimoxctl got, if it ran."""
        seen.unlink(missing_ok=True)
        done = subprocess.run(["sh", plugin.as_posix(), "call", method], input=(json.dumps(args) + "\n").encode(),
                              stdout=subprocess.PIPE, check=True,
                              env={**os.environ, "PYTHONUTF8": "1", "CTL_FAILS": ctl_fails,
                                   "TEST_USER": user, "TEST_DIR": directory})
        ran = seen.read_text(encoding="utf-8").splitlines() if seen.exists() else None
        return json.loads(done.stdout), ran

    for method, args, want in CASES:
        answer, ran = call(method, args)
        if isinstance(want, str):
            want = want.split(" ")
        if want is not None:
            want = ["--rpc-user", "mimox", "--data-dir", "/etc/mimox"] + want
        if ran != want or (answer != {"result": {"done": True}} if want else list(answer) != ["error"]):
            failed.append("%s %s ran %s and answered %s, want %s" % (method, args, ran, answer, want))
    if (tmp / "mimoxctl.stdin").read_text() != '{"name":"example.org","type":"A"}':
        failed.append("DNS request changed on its way to stdin")
    answer, _ = call("try_xray", NODE, ctl_fails="1")
    if answer != {"error": 'node "Edge" is gone'}:
        failed.append("a failed command answered %s" % answer)
    for user in ("routerproxy", "root"):
        answer, ran = call("inspect", {"run_user": "attacker"}, user=user, directory="/srv/my proxy")
        if ran != ["--rpc-user", user, "--data-dir", "/srv/my proxy", "session", "inspect", "--json"]:
            failed.append("unexpected service identity or data directory: %s" % ran)
    staged = tmp / "backup"
    password = {"passphrase": "local test"}

    def transfer(answer):
        """The file the plugin named; anything but a plain name fails."""
        name = answer.get("result")
        if not isinstance(name, str) or not re.fullmatch(r"transfer\.[A-Za-z0-9]{6}", name):
            sys.exit("no transfer in %s" % answer)
        return staged / name

    answer, _ = call("backup_export", password, ctl_fails="1")
    if "error" not in answer or list(staged.iterdir()):
        failed.append("failed export left a file")
    plain = transfer(call("backup_export", {"passphrase": ""})[0])
    secret = transfer(call("backup_export", password)[0])
    if plain.read_bytes() != b"plain" or secret.read_bytes() != b"local test":
        failed.append("two exports did not keep an archive each")
    if secret.stat().st_mode & 0o777 != 0o600:
        failed.append("an export is readable by others")

    # An upload and an export at once, and a failure late in the export.
    upload = transfer(call("backup_prepare", {})[0])
    answer, _ = call("backup_import", {**password, "file": upload.name})
    if "error" not in answer or upload.exists():
        failed.append("restored a file nothing was uploaded to")
    upload = transfer(call("backup_prepare", {})[0])
    upload.write_bytes(b"local test")
    with concurrent.futures.ThreadPoolExecutor(1) as pool:
        pending = pool.submit(call, "backup_export", password, "late")
        try:
            deadline = time.monotonic() + 20
            while not (tmp / "mimoxctl.ready").exists():
                if pending.done() or time.monotonic() > deadline:
                    sys.exit("the export did not reach the first write")
                time.sleep(0.05)
            answer, _ = call("backup_import", {**password, "file": upload.name})
            if answer != {"result": {"done": True}} or upload.exists():
                failed.append("restore beside an export answered %s" % answer)
        finally:
            (tmp / "mimoxctl.release").touch()
        if "error" not in pending.result()[0] or not secret.exists():
            failed.append("a late failure answered success or took another export")
    upload = transfer(call("backup_prepare", {})[0])
    upload.write_bytes(b"other")
    answer, _ = call("backup_import", {**password, "file": upload.name})
    if "error" not in answer or upload.exists():
        failed.append("a failed restore kept the upload")
    for name in ("", "../mimox", "transfer.abc12/", "transfer.abc123\n", "backup.mimoxbak"):
        if call("backup_import", {**password, "file": name}) != ({"error": "invalid backup file"}, None):
            failed.append("took %r for a backup file" % name)
    for _ in range(6):
        last = transfer(call("backup_prepare", {})[0])
    if len(list(staged.iterdir())) != 4 or not last.exists():
        failed.append("old transfers pile up: %s" % sorted(staged.iterdir()))

if failed:
    sys.exit("\n".join(failed))
print("rpcd ok: %d argument cases and the backup transfers of the real plugin" % len(CASES))
