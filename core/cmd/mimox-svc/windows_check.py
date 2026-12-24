"""Uses the packed Windows app for real: the system proxy, then the TUN of an
installed mimox-svc. CI only, elevated: it installs a service and changes the
system proxy, routes and DNS while it runs.

    python windows_check.py <directory with mimoxd.exe, mimox-svc.exe and the engines>

The only node is a proxy in this script that answers every request itself
with its mark, so an answer with the mark came through MimoX and one without
it did not.
"""

import base64, http.server, json, os, pathlib, subprocess, sys, tempfile, threading, time, urllib.error, urllib.request, winreg

APP = pathlib.Path(sys.argv[1]).resolve()
MARK = "answered by the test node"
URL = "http://cp.cloudflare.com/generate_204"
SETTINGS = r"Software\Microsoft\Windows\CurrentVersion\Internet Settings"


class Node(http.server.BaseHTTPRequestHandler):
    def do_CONNECT(self):
        self.send_response(200)
        self.end_headers()
        self.raw_requestline = self.rfile.readline()
        if self.raw_requestline and self.parse_request():
            self.do_GET()

    def do_GET(self):
        body = f"{MARK}: {self.headers['Host']}".encode()
        self.send_response(200)
        # Windows PowerShell prints an untyped body as numbers.
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
        self.close_connection = True

    def log_message(self, *args):
        pass


class Daemon:
    """The packed mimoxd, driven through its API as the app drives it."""

    local = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def __init__(self, home):
        self.home, self.requests = home, 0
        self.start()

    def start(self):
        endpoint = self.home / "daemon.json"
        endpoint.unlink(missing_ok=True)
        self.process = subprocess.Popen([
            APP / "mimoxd.exe", "--data-dir", self.home, "--listen", "127.0.0.1:0",
            "--mihomo-bin", APP / "mihomo.exe", "--xray-bin", APP / "xray.exe",
        ])
        wait("daemon", endpoint.exists)
        self.endpoint = json.loads(endpoint.read_text())
        wait("daemon answer", lambda: self.call("GET", "/v1/hello"))

    def call(self, method, path, body=None):
        request = urllib.request.Request(
            f"http://{self.endpoint['address']}{path}",
            method=method,
            data=None if body is None else json.dumps(body).encode(),
            headers={
                "Content-Type": "application/json",
                "X-Mimox-Version": "1",
                "Authorization": f"Bearer {self.endpoint['token']}",
            },
        )
        try:
            with self.local.open(request, timeout=60) as answer:
                return json.load(answer)
        except urllib.error.HTTPError as e:
            sys.exit(f"{method} {path}: {e.code} {e.read().decode()}")

    def inspect(self):
        return self.call("GET", "/v1/session/inspect")

    def submit(self, command, **payload):
        now = self.inspect()
        self.requests += 1
        request = {
            "clientId": "windows-check", "requestId": f"{os.getpid()}-{self.requests}",
            "catalogEpoch": now["catalogEpoch"], "expectedGeneration": now["generation"],
            "command": command, "payload": payload,
        }
        self.call("POST", "/v1/session/submit", request)
        result = {}

        def finished():
            result.update(self.call("POST", "/v1/session/result", request))
            return result["status"] not in ("Accepted", "Running")

        wait(command, finished, 90)
        print(command, payload, result["status"], json.dumps(result.get("resources")), flush=True)
        assert result["status"] == "Succeeded", result


def wait(what, check, seconds=30):
    end = time.time() + seconds
    while True:
        try:
            if check():
                return
            error = "not yet"
        except (OSError, ValueError) as e:
            error = e
        if time.time() > end:
            subprocess.run(["ipconfig", "/all"])
            sys.exit(f"{what}: {error}")
        time.sleep(0.5)


def run(*command):
    done = subprocess.run(command, capture_output=True, text=True, timeout=60)
    return done.stdout + done.stderr


def direct():
    """A program that knows nothing of the system proxy."""
    return run("curl.exe", "--silent", "--show-error", "--noproxy", "*", "--max-time", "10", "--write-out", "%{http_code}", URL)


def other():
    """The same program under a name no rule lists."""
    return run(OTHER, "--silent", "--show-error", "--noproxy", "*", "--max-time", "10", "--write-out", "%{http_code}", URL)


def through_system_proxy():
    """Windows PowerShell follows the user's system proxy."""
    return run("powershell.exe", "-NoProfile", "-Command", f"(Invoke-WebRequest -UseBasicParsing {URL}).Content")


def system_proxy():
    with winreg.OpenKey(winreg.HKEY_CURRENT_USER, SETTINGS) as key:
        def value(name):
            try:
                return winreg.QueryValueEx(key, name)[0]
            except FileNotFoundError:
                return None

        return {name: value(name) for name in ("ProxyEnable", "ProxyServer", "ProxyOverride", "AutoConfigURL")}


def set_system_proxy(server):
    with winreg.OpenKey(winreg.HKEY_CURRENT_USER, SETTINGS, access=winreg.KEY_SET_VALUE) as key:
        winreg.SetValueEx(key, "ProxyServer", 0, winreg.REG_SZ, server)
        winreg.SetValueEx(key, "ProxyEnable", 0, winreg.REG_DWORD, 0)


def check_system_proxy(daemon, profile):
    # What the user had set must come back as it was.
    set_system_proxy("192.0.2.1:8080")
    before = system_proxy()
    daemon.submit("start", profileId=profile, systemProxy=True)
    assert system_proxy()["ProxyEnable"] == 1, system_proxy()
    wait("system proxy", lambda: MARK in through_system_proxy())
    assert "204" in direct(), "a program without the proxy was taken over"
    daemon.submit("stop")
    assert system_proxy() == before, (system_proxy(), before)

    # The daemon dies with the proxy set: the next one puts it back.
    daemon.submit("start", profileId=profile, systemProxy=True)
    daemon.process.kill()
    daemon.process.wait()
    assert system_proxy()["ProxyEnable"] == 1
    daemon.start()
    wait("system proxy restored after a crash", lambda: system_proxy() == before)
    print("system proxy ok", flush=True)


def check_tun(daemon, profile):
    daemon.submit("start", profileId=profile, systemProxy=False, privileged={"mode": "tun"})
    wait("TUN", lambda: MARK in direct())
    daemon.submit("stop")
    wait("network after the TUN", lambda: direct() == "204")

    # Only the listed programs.
    daemon.call("POST", "/v1/proxifier-rules/upsert", {
        "name": "curl", "matchKind": "exe_name", "pattern": "curl.exe", "action": "follow_rules",
    })
    daemon.submit("start", profileId=profile, systemProxy=False, privileged={"mode": "tun_only"})
    wait("listed program", lambda: MARK in direct())
    wait("program not listed", lambda: other() == "204")
    daemon.submit("set_privileged", privileged={"mode": "off"})
    wait("network with the takeover off", lambda: direct() == "204")

    # mihomo dies under the TUN: the network comes back by itself.
    daemon.submit("set_privileged", privileged={"mode": "tun"})
    wait("TUN again", lambda: MARK in direct())
    subprocess.run(["taskkill", "/F", "/IM", "mihomo.exe"], check=True)
    wait("network after mihomo died", lambda: direct() == "204", 60)
    print("tun ok", flush=True)


assert os.environ.get("GITHUB_ACTIONS") == "true", "this changes the system's network: CI only"
OTHER = str(pathlib.Path(tempfile.mkdtemp()) / "other.exe")
subprocess.run(["cmd", "/c", "copy", r"C:\Windows\System32\curl.exe", OTHER], check=True)
assert direct() == "204" == other(), "no network before the test"

node = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Node)
threading.Thread(target=node.serve_forever, daemon=True).start()
config = {
    "proxies": [{"name": "Node", "type": "http", "server": "127.0.0.1", "port": node.server_port}],
    "proxy-groups": [{"name": "Main", "type": "select", "proxies": ["Node"]}],
    "rules": ["MATCH,Main"],
}
sid = run("whoami", "/user", "/fo", "csv", "/nh").strip().split(",")[1].strip('"')
subprocess.run([APP / "mimox-svc.exe", "install", "-user", sid], check=True)
daemon = Daemon(pathlib.Path(tempfile.mkdtemp()))
try:
    imported = daemon.call("POST", "/v1/profiles/import", {
        "name": "Check", "content": base64.b64encode(json.dumps(config).encode()).decode(),
    })
    check_system_proxy(daemon, imported["id"])
    check_tun(daemon, imported["id"])
finally:
    daemon.process.kill()
    subprocess.run([APP / "mimox-svc.exe", "uninstall"], check=True)
wait("network at the end", lambda: direct() == "204")
