#!/usr/bin/env python3
"""Exercise rpcd argument validation, service identity and backup descriptors."""
import concurrent.futures, json, os, pathlib, subprocess, sys, tempfile, time

files = pathlib.Path(__file__).parent / "files"
failed = []

METHODS = ["solo", "place", "locate", "try_xray"]
acl = json.loads((files / "luci-app-mimox.json").read_text(encoding="utf-8"))
for method in METHODS:
    granted = [(name, mode) for name, group in acl.items() for mode in ("read", "write")
               for m in group.get(mode, {}).get("ubus", {}).get("mimox", []) if m == method]
    if granted != [("luci-app-mimox-admin", "write")]:
        failed.append("%s is granted by %s, want Admin write only" % (method, granted))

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
    answer, _ = call("try_xray", NODE, ctl_fails="1")
    if answer != {"error": 'node "Edge" is gone'}:
        failed.append("a failed command answered %s" % answer)
    for user in ("routerproxy", "root"):
        answer, ran = call("inspect", {"run_user": "attacker"}, user=user, directory="/srv/my proxy")
        if ran != ["--rpc-user", user, "--data-dir", "/srv/my proxy", "session", "inspect", "--json"]:
            failed.append("unexpected service identity or data directory: %s" % ran)
    archive = tmp / "backup" / "backup.mimoxbak"
    password = {"passphrase": "local test"}
    answer, _ = call("backup_export", password, ctl_fails="1")
    if "error" not in answer or list(archive.parent.iterdir()):
        failed.append("failed first export left a file")
    answer, _ = call("backup_export", {"passphrase": ""})
    if "result" not in answer or archive.read_bytes() != b"plain":
        failed.append("export without a passphrase failed")
    for action in ("backup_export", "backup_import"):
        answer, ran = call(action, password)
        if answer != {"result": {"done": True}} or archive.read_bytes() != b"local test":
            failed.append("%s did not keep the archive separate from stdin" % action)
    answer, _ = call("backup_export", password, ctl_fails="1")
    if "error" not in answer or not archive.exists() or archive.read_bytes() != b"local test":
        failed.append("failed export discarded the previous backup")

    # Pause A after its first write. Publish B, then let A fail.
    with concurrent.futures.ThreadPoolExecutor(1) as pool:
        pending = pool.submit(call, "backup_export", password, "late")
        try:
            deadline = time.monotonic() + 20
            while not (tmp / "mimoxctl.ready").exists():
                if pending.done() or time.monotonic() > deadline:
                    sys.exit("export A did not reach the first write")
                time.sleep(0.05)
            if not archive.exists() or archive.read_bytes() != b"local test":
                failed.append("unfinished export visible to readers")
            answer, _ = call("backup_export", {"passphrase": "winner"})
            if "result" not in answer or archive.read_bytes() != b"winner":
                failed.append("export B was not published")
        finally:
            (tmp / "mimoxctl.release").touch()
        if "error" not in pending.result()[0] or not archive.exists() or archive.read_bytes() != b"winner":
            failed.append("late failure of A discarded successful export B")
    if list(archive.parent.iterdir()) != [archive] or archive.stat().st_mode & 0o777 != 0o600:
        failed.append("unexpected staging files or permissions")
    archive.unlink(missing_ok=True)
    archive.mkdir()
    answer, _ = call("backup_export", password)
    if "error" not in answer or list(archive.iterdir()) or list(archive.parent.iterdir()) != [archive]:
        failed.append("publication into a directory succeeded or leaked a file")

if failed:
    sys.exit("\n".join(failed))
print("rpcd ok: %d calls of the real plugin" % (len(CASES) + 11))
