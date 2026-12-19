"""Runs a real TUN on this Linux or macOS machine through the installed
mimox-svc, with a real mihomo as the user's core (CI; it changes routes and
DNS while it runs):

    sudo mimox-svc install -user $(id -u)
    python3 tun_check.py <mihomo>
"""

import json, os, secrets, socket, subprocess, sys, tempfile, time, urllib.request

SOCKET = "/run/mimox-svc.sock" if sys.platform == "linux" else "/var/run/mimox-svc.sock"
PORT = 17891
URL = "http://cp.cloudflare.com/generate_204"
HOST = "cp.cloudflare.com"


def call(**request):
    c = socket.socket(socket.AF_UNIX)
    c.settimeout(30)
    c.connect(SOCKET)
    c.sendall(json.dumps(request).encode() + b"\n")
    answer = json.loads(c.makefile().readline())
    print(request["cmd"], json.dumps({k: v for k, v in answer.items() if k != "conns"}), flush=True)
    return answer


def fetch():
    return urllib.request.urlopen(URL, timeout=15).status


def wait(what, check, seconds=20):
    end = time.time() + seconds
    while True:
        try:
            if check():
                return
            error = "not yet"
        except OSError as e:
            error = e
        if time.time() > end:
            subprocess.run(["resolvectl", "status"] if sys.platform == "linux" else ["scutil", "--dns"])
            sys.exit(f"{what}: {error}")
        time.sleep(0.5)


def main(mihomo):
    assert fetch() == 204, "no network before the test"
    user, password = secrets.token_hex(8), secrets.token_hex(16)
    with tempfile.TemporaryDirectory() as home:
        with open(os.path.join(home, "config.yaml"), "w") as f:
            json.dump({
                "socks-port": PORT, "bind-address": "127.0.0.1", "mode": "rule", "log-level": "info",
                "authentication": [f"{user}:{password}"], "skip-auth-prefixes": [],
                "rules": ["MATCH,DIRECT"],
            }, f)
        log_path = os.path.join(home, "log")
        with open(log_path, "w") as log:
            core = subprocess.Popen([mihomo, "-d", home], stdout=log, stderr=log)
        seen = lambda: HOST in open(log_path).read()
        try:
            wait("status", lambda: call(cmd="status")["version"] == "6")
            wait("core", lambda: socket.create_connection(("127.0.0.1", PORT), 1).close() is None)
            tun = {"core_port": PORT, "user": user, "pass": password, "rules": []}

            # Several times: the system's network manager looks at each new
            # link while its resolver is being set.
            for _ in range(5):
                open(log_path, "w").close()
                started = call(cmd="start", tun=tun, expected_run_id="")
                assert started["ok"] and started["running"], started
                # Through the TUN, and the core sees the name, not an address
                # (the resolver is set in the background).
                wait("name through the TUN", lambda: fetch() == 204 and seen())
                mine = [c for c in call(cmd="conns").get("conns") or [] if HOST in c["host"]]
                print("seen by the service:", mine, flush=True)
                assert not call(cmd="stop", expected_run_id="0" * 32)["ok"], "stopped by someone else"
                assert call(cmd="stop", expected_run_id=started["run_id"])["ok"]
                wait("network after stop", lambda: fetch() == 204)

            # Only the listed programs: Python alone, by name.
            name = os.path.basename(os.path.realpath(sys.executable))
            open(log_path, "w").close()
            rules = [{"kind": "name-wildcard", "pattern": "python*", "action": "core"}]
            only = call(cmd="start", tun={**tun, "only": True, "rules": rules}, expected_run_id="")
            assert only["ok"], only
            wait(f"{name} through the TUN", lambda: fetch() == 204 and seen())

            # The core dies: the service lets go by itself.
            core.kill()
            core.wait()
            wait("release after the core died", lambda: not call(cmd="status")["running"], 30)
            wait("network after that", lambda: fetch() == 204)
        finally:
            core.kill()
            print(open(log_path).read(), flush=True)
            call(cmd="status")
    print("tun ok")


main(sys.argv[1])
