package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

// fakeRunner stands in for the desktop settings tools so that no test ever
// touches the real networksetup, gsettings or KDE configuration.
type fakeRunner struct {
	mu     sync.Mutex
	tools  map[string]bool
	handle func(name string, args []string) (string, error)
	calls  []string
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	if f.tools[name] {
		return name, nil
	}
	return "", fmt.Errorf("%s: executable file not found", name)
}

func (f *fakeRunner) Run(_ context.Context, name string, args []string, _ []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	out, err := f.handle(name, args)
	return []byte(out), err
}

// writes counts calls that change settings; reads are free.
func (f *fakeRunner) writes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		if strings.Contains(call, " -set") || strings.HasPrefix(call, "gsettings set") || strings.HasPrefix(call, "kwriteconfig") {
			n++
		}
	}
	return n
}

// --- macOS networksetup ---

type macProxy struct {
	Enabled bool
	Server  string
	Port    int
	Auth    bool
}

type macService struct {
	Web, Secure, Socks macProxy
	PAC                macProxy // Server holds the URL
	Bypass             []string
}

type fakeNetworkSetup struct {
	mu       sync.Mutex
	order    []string // listing order; "*" prefix marks a disabled service
	services map[string]*macService
	failSet  string // a setter that prints an error instead of applying
}

func newFakeNetworkSetup() *fakeNetworkSetup {
	return &fakeNetworkSetup{
		order: []string{"Wi-Fi", "*Bluetooth PAN", "Ethernet"},
		services: map[string]*macService{
			"Wi-Fi": {
				PAC:    macProxy{Enabled: true, Server: "http://pac.example/wpad.dat"},
				Bypass: []string{"*.corp.example", "intranet"},
			},
			"Bluetooth PAN": {},
			"Ethernet":      {Web: macProxy{Server: "stale.example", Port: 3128}},
		},
	}
}

func (n *fakeNetworkSetup) proxy(service *macService, flag string) *macProxy {
	switch {
	case strings.Contains(flag, "secureweb"):
		return &service.Secure
	case strings.Contains(flag, "socks"):
		return &service.Socks
	case strings.Contains(flag, "autoproxy"):
		return &service.PAC
	}
	return &service.Web
}

func (n *fakeNetworkSetup) handle(name string, args []string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if name != NetworkSetup {
		return "", fmt.Errorf("unexpected tool %s", name)
	}
	flag := args[0]
	if flag == "-listallnetworkservices" {
		return "An asterisk (*) denotes that a network service is disabled.\n" + strings.Join(n.order, "\n") + "\n", nil
	}
	service, ok := n.services[args[1]]
	if !ok {
		return args[1] + " is not a recognized network service.\n", nil
	}
	if strings.HasPrefix(flag, "-set") && flag == n.failSet {
		return "** Error: Unable to commit changes to network database.\n", nil
	}
	switch {
	case flag == "-getproxybypassdomains":
		if len(service.Bypass) == 0 {
			return "There aren't any bypass domains set on " + args[1] + ".\n", nil
		}
		return strings.Join(service.Bypass, "\n") + "\n", nil
	case flag == "-setproxybypassdomains":
		service.Bypass = nil
		if args[2] != "Empty" {
			service.Bypass = append([]string(nil), args[2:]...)
		}
	case flag == "-getautoproxyurl":
		url := service.PAC.Server
		if url == "" {
			url = "(null)"
		}
		return fmt.Sprintf("URL: %s\nEnabled: %s\n", url, yesNo(service.PAC.Enabled)), nil
	case flag == "-setautoproxyurl":
		service.PAC = macProxy{Enabled: true, Server: args[2]}
	case strings.HasPrefix(flag, "-get"):
		p := n.proxy(service, flag)
		auth := 0
		if p.Auth {
			auth = 1
		}
		return fmt.Sprintf("Enabled: %s\nServer: %s\nPort: %d\nAuthenticated Proxy Enabled: %d\n", yesNo(p.Enabled), p.Server, p.Port, auth), nil
	case strings.HasSuffix(flag, "state"):
		n.proxy(service, flag).Enabled = args[2] == "on"
	default:
		var port int
		fmt.Sscan(args[3], &port)
		*n.proxy(service, flag) = macProxy{Enabled: true, Server: args[2], Port: port}
	}
	return "", nil
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

func (n *fakeNetworkSetup) state() map[string]macService {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[string]macService{}
	for name, s := range n.services {
		c := *s
		c.Bypass = append([]string(nil), s.Bypass...)
		out[name] = c
	}
	return out
}

func (n *fakeNetworkSetup) edit(service string, change func(*macService)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	change(n.services[service])
}

func macAdapter(t *testing.T, dir string, n *fakeNetworkSetup) (*Adapter, *fakeRunner) {
	t.Helper()
	runner := &fakeRunner{tools: map[string]bool{NetworkSetup: true}, handle: n.handle}
	a, err := NewMac(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Capabilities().SystemProxySupported {
		t.Fatalf("macOS capture unavailable: %+v", a.unavailable(true).Reason)
	}
	return a, runner
}

// enabledEqual compares services the way the system uses them: a disabled
// proxy keeps whatever server it last had, which networksetup cannot clear.
func enabledEqual(left, right map[string]macService) bool {
	norm := func(m map[string]macService) map[string]macService {
		out := map[string]macService{}
		for name, s := range m {
			for _, p := range []*macProxy{&s.Web, &s.Secure, &s.Socks, &s.PAC} {
				if !p.Enabled {
					*p = macProxy{}
				}
			}
			if len(s.Bypass) == 0 {
				s.Bypass = nil
			}
			out[name] = s
		}
		return out
	}
	return reflect.DeepEqual(norm(left), norm(right))
}

func TestMacCaptureKeepsOriginalPACAcrossPortSwitchAndRestores(t *testing.T) {
	n := newFakeNetworkSetup()
	original := n.state()
	a, runner := macAdapter(t, t.TempDir(), n)
	for _, port := range []int{17890, 17891} {
		fact, err := a.Apply(t.Context(), testDeployment(port))
		if err != nil || fact.Owner != session.OwnerMimoX {
			t.Fatalf("apply %d = %+v, %v", port, fact, err)
		}
		want := macProxy{Enabled: true, Server: "127.0.0.1", Port: port}
		for _, name := range []string{"Wi-Fi", "Ethernet"} {
			s := n.state()[name]
			if s.Web != want || s.Secure != want || s.Socks != want || s.PAC.Enabled || len(s.Bypass) != len(macBypass) {
				t.Fatalf("%s after apply %d = %+v", name, port, s)
			}
		}
	}
	if !reflect.DeepEqual(n.state()["Bluetooth PAN"], original["Bluetooth PAN"]) {
		t.Fatal("disabled network service was changed")
	}
	// The restored PAC is on and no longer MimoX's.
	fact, err := a.Release(t.Context())
	if err != nil || fact.Owner != session.OwnerExternal || fact.Target != "http://pac.example/wpad.dat" {
		t.Fatalf("release = %+v, %v", fact, err)
	}
	// The earliest original survives the port switch: PAC and bypass return.
	if !enabledEqual(n.state(), original) || n.state()["Wi-Fi"].PAC.Server != "http://pac.example/wpad.dat" {
		t.Fatalf("restored = %+v, want %+v", n.state(), original)
	}
	if receiptExists(a.receiptPath) || runner.writes() == 0 {
		t.Fatal("release left a receipt or never wrote")
	}
}

func TestMacCompleteExternalTakeoverIsNotOverwritten(t *testing.T) {
	n := newFakeNetworkSetup()
	a, runner := macAdapter(t, t.TempDir(), n)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	other := macProxy{Enabled: true, Server: "10.0.0.2", Port: 8080}
	for _, name := range []string{"Wi-Fi", "Ethernet"} {
		n.edit(name, func(s *macService) {
			s.Web, s.Secure, s.Socks = other, other, other
			s.PAC = macProxy{Enabled: true, Server: "http://other.example/proxy.pac"}
			s.Bypass = []string{"other.example"}
		})
	}
	before, writes := n.state(), runner.writes()
	fact, err := a.Release(t.Context())
	if err != nil || fact.Owner != session.OwnerExternal {
		t.Fatalf("release = %+v, %v", fact, err)
	}
	if !reflect.DeepEqual(n.state(), before) || runner.writes() != writes || receiptExists(a.receiptPath) {
		t.Fatal("external takeover was overwritten or its receipt kept")
	}
}

func TestMacMixedConflictNeedsExplicitRepair(t *testing.T) {
	for _, action := range []string{"restoreOriginal", "keepCurrent"} {
		t.Run(action, func(t *testing.T) {
			n := newFakeNetworkSetup()
			original := n.state()
			a, runner := macAdapter(t, t.TempDir(), n)
			if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
				t.Fatal(err)
			}
			n.edit("Ethernet", func(s *macService) { s.Socks = macProxy{Enabled: true, Server: "10.0.0.3", Port: 1080} })
			before, writes := n.state(), runner.writes()
			fact, err := a.Release(t.Context())
			if !errors.Is(err, ErrConflict) || fact.Owner != session.OwnerMixed {
				t.Fatalf("mixed release = %+v, %v", fact, err)
			}
			if !reflect.DeepEqual(n.state(), before) || runner.writes() != writes {
				t.Fatal("mixed release changed settings")
			}
			if _, err := a.Repair(t.Context(), action); err != nil {
				t.Fatal(err)
			}
			if action == "restoreOriginal" && !enabledEqual(n.state(), original) {
				t.Fatalf("restoreOriginal = %+v", n.state())
			}
			if action == "keepCurrent" && !reflect.DeepEqual(n.state(), before) {
				t.Fatal("keepCurrent changed settings")
			}
			if receiptExists(a.receiptPath) {
				t.Fatal("repair left the receipt")
			}
		})
	}
}

func TestMacRefusesAuthenticatedProxyWithoutWriting(t *testing.T) {
	n := newFakeNetworkSetup()
	n.edit("Ethernet", func(s *macService) { s.Web = macProxy{Enabled: true, Server: "corp", Port: 8080, Auth: true} })
	a, runner := macAdapter(t, t.TempDir(), n)
	fact, err := a.Apply(t.Context(), testDeployment(17890))
	if err == nil || fact.Reason == nil || fact.Reason.Code != "UnsupportedSetting" || runner.writes() != 0 || receiptExists(a.receiptPath) {
		t.Fatalf("authenticated apply = %+v, %v (writes %d)", fact, err, runner.writes())
	}
}

func TestMacErrorOutputRollsBackApply(t *testing.T) {
	n := newFakeNetworkSetup()
	n.failSet = "-setsocksfirewallproxy"
	original := n.state()
	a, _ := macAdapter(t, t.TempDir(), n)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err == nil || !strings.Contains(err.Error(), "Unable to commit") {
		t.Fatalf("apply error = %v", err)
	}
	if !enabledEqual(n.state(), original) {
		t.Fatalf("failed apply left %+v", n.state())
	}
}

func TestMacReleaseAfterRestartUsesReceiptServices(t *testing.T) {
	n := newFakeNetworkSetup()
	original := n.state()
	dir := t.TempDir()
	a, _ := macAdapter(t, dir, n)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	n.order = []string{"Wi-Fi", "*Ethernet"} // disabled after the apply
	n.mu.Unlock()
	restarted, _ := macAdapter(t, dir, n)
	if _, err := restarted.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !enabledEqual(n.state(), original) {
		t.Fatalf("Ethernet was not restored: %+v", n.state()["Ethernet"])
	}
}

func TestMacUnavailableWithoutToolOrService(t *testing.T) {
	n := newFakeNetworkSetup()
	n.order = []string{"*Wi-Fi"}
	cases := map[string]*fakeRunner{
		"missing networksetup": {tools: map[string]bool{}, handle: n.handle},
		"no enabled service":   {tools: map[string]bool{NetworkSetup: true}, handle: n.handle},
	}
	for name, runner := range cases {
		t.Run(name, func(t *testing.T) {
			a, err := NewMac(t.TempDir(), runner)
			if err != nil {
				t.Fatal(err)
			}
			fact, err := a.Apply(t.Context(), testDeployment(17890))
			if a.Capabilities().SystemProxySupported || !errors.Is(err, ErrUnsupported) || fact.Reason.Code != "Unsupported" || fact.Reason.Message == "" {
				t.Fatalf("apply = %+v, %v", fact, err)
			}
			if runner.writes() != 0 {
				t.Fatal("unavailable capture wrote settings")
			}
		})
	}
}

// --- Linux GNOME and KDE ---

type fakeKeys struct {
	mu     sync.Mutex
	values map[string]string
}

func (k *fakeKeys) snapshot() map[string]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[string]string{}
	for key, value := range k.values {
		out[key] = value
	}
	return out
}

func (k *fakeKeys) set(key, value string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.values[key] = value
}

func newFakeGnome() *fakeKeys {
	return &fakeKeys{values: map[string]string{
		"org.gnome.system.proxy mode":                    "'auto'",
		"org.gnome.system.proxy autoconfig-url":          "'http://pac.example/wpad.dat'",
		"org.gnome.system.proxy ignore-hosts":            "['localhost', 'intranet']",
		"org.gnome.system.proxy.http use-authentication": "false",
		"org.gnome.system.proxy.http host":               "''",
		"org.gnome.system.proxy.http port":               "0",
		"org.gnome.system.proxy.https host":              "''",
		"org.gnome.system.proxy.https port":              "0",
		"org.gnome.system.proxy.socks host":              "'old-socks'",
		"org.gnome.system.proxy.socks port":              "1080",
		"org.gnome.desktop.interface clock-show":         "true",
	}}
}

func (k *fakeKeys) gsettings(name string, args []string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch args[0] {
	case "list-keys":
		return "mode\nautoconfig-url\nignore-hosts\n", nil
	case "get":
		value, ok := k.values[args[1]+" "+args[2]]
		if !ok {
			return "", errors.New("No such key")
		}
		return value + "\n", nil
	case "set":
		k.values[args[1]+" "+args[2]] = args[3]
		return "", nil
	}
	return "", fmt.Errorf("unexpected %s %v", name, args)
}

func newFakeKDE() *fakeKeys {
	return &fakeKeys{values: map[string]string{
		"ProxyType":           "2",
		"Proxy Config Script": "http://pac.example/kde.pac",
		"NoProxyFor":          "intranet",
		"socksProxy":          "socks://old-socks 1080",
	}}
}

func (k *fakeKeys) kconfig(name string, args []string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(args) < 6 || args[1] != "kioslaverc" || args[3] != "Proxy Settings" {
		return "", fmt.Errorf("unexpected %s %v", name, args)
	}
	key := args[5]
	switch {
	case strings.HasPrefix(name, "kreadconfig"):
		return k.values[key] + "\n", nil
	case args[6] == "--delete":
		delete(k.values, key)
	default:
		k.values[key] = args[6]
	}
	return "", nil
}

func desktopEnv(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

var gnomeSession = map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus", "XDG_CURRENT_DESKTOP": "ubuntu:GNOME"}
var kdeSession = map[string]string{"DISPLAY": ":0", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus", "XDG_CURRENT_DESKTOP": "KDE"}

func desktopAdapter(t *testing.T, env map[string]string, runner *fakeRunner) *Adapter {
	t.Helper()
	a, err := NewDesktop(t.TempDir(), desktopEnv(env), runner)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Capabilities().SystemProxySupported {
		t.Fatalf("desktop capture unavailable: %+v", a.unavailable(true).Reason)
	}
	return a
}

func gnomeRunner(k *fakeKeys) *fakeRunner {
	return &fakeRunner{tools: map[string]bool{"gsettings": true}, handle: k.gsettings}
}

func kdeRunner(k *fakeKeys, version string) *fakeRunner {
	return &fakeRunner{tools: map[string]bool{"kreadconfig" + version: true, "kwriteconfig" + version: true, "dbus-send": true},
		handle: func(name string, args []string) (string, error) {
			if name == "dbus-send" {
				return "", nil
			}
			return k.kconfig(name, args)
		}}
}

func TestGnomeCaptureKeepsOriginalPACAcrossPortSwitchAndRestores(t *testing.T) {
	k := newFakeGnome()
	original := k.snapshot()
	a := desktopAdapter(t, gnomeSession, gnomeRunner(k))
	for _, port := range []int{17890, 17891} {
		fact, err := a.Apply(t.Context(), testDeployment(port))
		if err != nil || fact.Owner != session.OwnerMimoX || fact.Target != fmt.Sprintf("127.0.0.1:%d", port) {
			t.Fatalf("apply %d = %+v, %v", port, fact, err)
		}
		now := k.snapshot()
		if now["org.gnome.system.proxy mode"] != "'manual'" || now["org.gnome.system.proxy.socks port"] != fmt.Sprint(port) ||
			now["org.gnome.system.proxy autoconfig-url"] != "''" {
			t.Fatalf("after apply %d: %v", port, now)
		}
	}
	if _, err := a.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(k.snapshot(), original) || receiptExists(a.receiptPath) {
		t.Fatalf("restored = %v, want %v", k.snapshot(), original)
	}
}

func TestGnomeCompleteExternalTakeoverIsNotOverwritten(t *testing.T) {
	k := newFakeGnome()
	runner := gnomeRunner(k)
	a := desktopAdapter(t, gnomeSession, runner)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	for _, field := range gnomeFields {
		schema, key := gnomeKey(field)
		k.set(schema+" "+key, "'external'")
	}
	before, writes := k.snapshot(), runner.writes()
	fact, err := a.Release(t.Context())
	if err != nil || fact.Owner != session.OwnerExternal || !reflect.DeepEqual(k.snapshot(), before) || runner.writes() != writes {
		t.Fatalf("release = %+v, %v", fact, err)
	}
}

func TestGnomeMixedConflictNeedsExplicitRepair(t *testing.T) {
	k := newFakeGnome()
	original := k.snapshot()
	runner := gnomeRunner(k)
	a := desktopAdapter(t, gnomeSession, runner)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	k.set("org.gnome.system.proxy ignore-hosts", "['external']")
	writes := runner.writes()
	if fact, err := a.Release(t.Context()); !errors.Is(err, ErrConflict) || fact.Owner != session.OwnerMixed || runner.writes() != writes {
		t.Fatalf("mixed release = %+v, %v", fact, err)
	}
	if _, err := a.Repair(t.Context(), "restoreOriginal"); err != nil || !reflect.DeepEqual(k.snapshot(), original) {
		t.Fatalf("restoreOriginal = %v, %v", k.snapshot(), err)
	}
}

func TestKDECaptureRestoresScriptAndDeletesAddedKeys(t *testing.T) {
	k := newFakeKDE()
	original := k.snapshot()
	a := desktopAdapter(t, kdeSession, kdeRunner(k, "6"))
	for _, port := range []int{17890, 17891} {
		fact, err := a.Apply(t.Context(), testDeployment(port))
		if err != nil || fact.Owner != session.OwnerMimoX || fact.Target != fmt.Sprintf("127.0.0.1:%d", port) {
			t.Fatalf("apply %d = %+v, %v", port, fact, err)
		}
		if now := k.snapshot(); now["ProxyType"] != "1" || now["Proxy Config Script"] != "" {
			t.Fatalf("after apply %d: %v", port, now)
		}
	}
	if _, err := a.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(k.snapshot(), original) {
		t.Fatalf("restored = %v, want %v", k.snapshot(), original)
	}
}

func TestKDEMixedConflictKeepCurrent(t *testing.T) {
	k := newFakeKDE()
	runner := kdeRunner(k, "5")
	a := desktopAdapter(t, kdeSession, runner)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	k.set("httpProxy", "http://external 3128")
	before, writes := k.snapshot(), runner.writes()
	if fact, err := a.Release(t.Context()); !errors.Is(err, ErrConflict) || fact.Owner != session.OwnerMixed || runner.writes() != writes {
		t.Fatalf("mixed release = %+v, %v", fact, err)
	}
	if _, err := a.Repair(t.Context(), "keepCurrent"); err != nil || !reflect.DeepEqual(k.snapshot(), before) || receiptExists(a.receiptPath) {
		t.Fatalf("keepCurrent = %v, %v", k.snapshot(), err)
	}
}

func TestLinuxDesktopUnavailableCases(t *testing.T) {
	failingSchema := &fakeRunner{tools: map[string]bool{"gsettings": true}, handle: func(string, []string) (string, error) {
		return "", errors.New("No such schema")
	}}
	cases := []struct {
		name   string
		env    map[string]string
		runner *fakeRunner
		reason string
	}{
		{"headless", map[string]string{"DBUS_SESSION_BUS_ADDRESS": "x"}, gnomeRunner(newFakeGnome()), "no graphical session"},
		{"no session bus", map[string]string{"DISPLAY": ":0"}, gnomeRunner(newFakeGnome()), "no desktop session bus"},
		{"KDE without kconfig tools", kdeSession, gnomeRunner(newFakeGnome()), "kreadconfig"},
		{"no gsettings", gnomeSession, &fakeRunner{tools: map[string]bool{}}, "no supported desktop proxy tool"},
		{"memory backend", map[string]string{"DISPLAY": ":0", "DBUS_SESSION_BUS_ADDRESS": "x", "GSETTINGS_BACKEND": "memory"}, gnomeRunner(newFakeGnome()), "memory backend"},
		{"no proxy schema", gnomeSession, failingSchema, "org.gnome.system.proxy"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, err := NewDesktop(t.TempDir(), desktopEnv(c.env), c.runner)
			if err != nil {
				t.Fatal(err)
			}
			fact, err := a.Apply(t.Context(), testDeployment(17890))
			if a.Capabilities().SystemProxySupported || !errors.Is(err, ErrUnsupported) || !strings.Contains(fact.Reason.Message, c.reason) {
				t.Fatalf("apply = %+v, %v", fact.Reason, err)
			}
			if c.runner.writes() != 0 {
				t.Fatal("unavailable capture wrote settings")
			}
		})
	}
}

func TestReceiptServicesIgnoresForeignOrBrokenReceipts(t *testing.T) {
	dir := t.TempDir()
	if got := receiptServices(dir); got != nil {
		t.Fatalf("no receipt = %v", got)
	}
	if err := os.MkdirAll(dir+"/session", 0700); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"{broken", `{"original":{"ProxyEnable":{}}}`} {
		if err := os.WriteFile(dir+"/session/sysproxy-receipt.json", []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if got := receiptServices(dir); got != nil {
			t.Fatalf("receipt %s = %v", body, got)
		}
	}
}
