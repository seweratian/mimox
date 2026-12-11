package capture

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/command"
	"github.com/seweratian/mimox/controlplane/session"
)

// GNOME's org.gnome.system.proxy keys as fields, in write order: the mode
// that turns the proxy on is written last and restored first. Values are
// GVariant text exactly as `gsettings get` prints and `gsettings set` takes.
// http.use-authentication is read so that an authenticated proxy is never
// taken over; its user and password are never read or stored.
var gnomeFields = []string{"ignore-hosts", "autoconfig-url", "http.use-authentication", "http.host", "http.port",
	"https.host", "https.port", "socks.host", "socks.port", "mode"}

// desktopCommandTimeout bounds each gsettings, kreadconfig or kwriteconfig
// call and desktopNotifyTimeout the best-effort KDE reload signal; the
// adapter's operation budget and the caller's context bound them too.
// Variables only so tests can shorten them.
var (
	desktopCommandTimeout = 5 * time.Second
	desktopNotifyTimeout  = 2 * time.Second
)

// runDesktop runs one settings tool within desktopCommandTimeout and ctx.
// When ctx ends, its error is what the caller gets.
func runDesktop(ctx context.Context, runner command.Runner, tool string, args []string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	call, cancel := context.WithTimeout(ctx, desktopCommandTimeout)
	defer cancel()
	out, err := runner.Run(call, tool, args, nil)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if call.Err() != nil {
		return nil, fmt.Errorf("%s %s did not finish within %s: %w", tool, args[0], desktopCommandTimeout, call.Err())
	}
	return out, err
}

const gnomeSchemaID = "org.gnome.system.proxy"

// GnomeSchema is the GNOME desktop proxy (also used by Cinnamon, Budgie and
// other GSettings-based desktops).
var GnomeSchema = Schema{
	Fields: gnomeFields,
	Desired: func(port int) Snapshot {
		host, number := Text("'127.0.0.1'"), Text(fmt.Sprint(port))
		return Snapshot{
			"ignore-hosts":            Text("['localhost', '127.0.0.0/8', '::1', '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16']"),
			"autoconfig-url":          Text("''"),
			"http.use-authentication": Text("false"),
			"http.host":               host, "http.port": number,
			"https.host": host, "https.port": number,
			"socks.host": host, "socks.port": number,
			"mode": Text("'manual'"),
		}
	},
	State: func(s Snapshot) (string, string) {
		switch s["mode"].text() {
		case "'none'":
			return session.ResourceOff, ""
		case "'manual'":
			return session.ResourceOn, unquote(s["http.host"].text()) + ":" + s["http.port"].text()
		case "'auto'":
			return session.ResourceOn, unquote(s["autoconfig-url"].text())
		}
		return session.ResourceUnknown, ""
	},
	// The account of an authenticated HTTP proxy is GNOME's alone: MimoX
	// would leave it switched on over its own port, and never reads the
	// password to put it back. Refused whether or not the proxy is on now,
	// because the switch stays set either way.
	Precheck: func(s Snapshot) error {
		if s["http.use-authentication"].text() == "true" {
			return fmt.Errorf("authenticated HTTP proxy is enabled (org.gnome.system.proxy.http use-authentication)")
		}
		return nil
	},
}

func unquote(gvariant string) string {
	return strings.TrimSuffix(strings.TrimPrefix(gvariant, "'"), "'")
}

func gnomeKey(field string) (schema, key string) {
	if group, key, ok := strings.Cut(field, "."); ok {
		return gnomeSchemaID + "." + group, key
	}
	return gnomeSchemaID, field
}

// GnomeStore reads and writes the GNOME proxy with gsettings.
type GnomeStore struct {
	Runner command.Runner
	Tool   string
}

func (s GnomeStore) Read() (Snapshot, error) { return s.ReadContext(context.Background()) }

func (s GnomeStore) Write(field string, value Value) error {
	return s.WriteContext(context.Background(), field, value)
}

func (s GnomeStore) ReadContext(ctx context.Context) (Snapshot, error) {
	out := make(Snapshot, len(gnomeFields))
	for _, field := range gnomeFields {
		schema, key := gnomeKey(field)
		raw, err := runDesktop(ctx, s.Runner, s.Tool, []string{"get", schema, key})
		if err != nil {
			return nil, err
		}
		out[field] = Text(strings.TrimSpace(string(raw)))
	}
	return out, nil
}

func (s GnomeStore) WriteContext(ctx context.Context, field string, value Value) error {
	if !value.Present {
		return fmt.Errorf("GNOME proxy key %s cannot be removed", field)
	}
	schema, key := gnomeKey(field)
	_, err := runDesktop(ctx, s.Runner, s.Tool, []string{"set", schema, key, value.text()})
	return err
}

// Notify is not needed: dconf notifies running applications itself.
func (GnomeStore) Notify() {}

// KDE keeps its proxy in kioslaverc; an empty value is an absent key.
var kdeFields = []string{"NoProxyFor", "Proxy Config Script", "httpProxy", "httpsProxy", "socksProxy", "ProxyType"}

// KDESchema is the KDE Plasma proxy. ProxyType 0 is none, 1 manual, 2 PAC,
// 3 automatic discovery and 4 environment variables.
var KDESchema = Schema{
	Fields: kdeFields,
	Desired: func(port int) Snapshot {
		return Snapshot{
			"NoProxyFor":          Text("localhost,127.0.0.0/8,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"),
			"Proxy Config Script": {},
			"httpProxy":           Text(fmt.Sprintf("http://127.0.0.1 %d", port)),
			"httpsProxy":          Text(fmt.Sprintf("http://127.0.0.1 %d", port)),
			"socksProxy":          Text(fmt.Sprintf("socks://127.0.0.1 %d", port)),
			"ProxyType":           Text("1"),
		}
	},
	State: func(s Snapshot) (string, string) {
		switch s["ProxyType"].text() {
		case "", "0":
			return session.ResourceOff, ""
		case "1":
			return session.ResourceOn, kdeEndpoint(s["httpProxy"].text())
		case "2":
			return session.ResourceOn, s["Proxy Config Script"].text()
		case "3", "4":
			return session.ResourceOn, ""
		}
		return session.ResourceUnknown, ""
	},
}

// kdeEndpoint turns "http://host port" or "http://host:port" into host:port.
func kdeEndpoint(value string) string {
	if _, rest, ok := strings.Cut(value, "://"); ok {
		value = rest
	}
	return strings.Replace(strings.TrimSpace(value), " ", ":", 1)
}

// KDEStore reads and writes kioslaverc with kreadconfig/kwriteconfig.
type KDEStore struct {
	Runner         command.Runner
	Reader, Writer string
}

func kdeArgs(key string) []string {
	return []string{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", key}
}

func (s KDEStore) Read() (Snapshot, error) { return s.ReadContext(context.Background()) }

func (s KDEStore) Write(field string, value Value) error {
	return s.WriteContext(context.Background(), field, value)
}

func (s KDEStore) ReadContext(ctx context.Context) (Snapshot, error) {
	out := make(Snapshot, len(kdeFields))
	for _, field := range kdeFields {
		raw, err := runDesktop(ctx, s.Runner, s.Reader, kdeArgs(field))
		if err != nil {
			return nil, err
		}
		if value := strings.TrimRight(string(raw), "\n"); value != "" {
			out[field] = Text(value)
		} else {
			out[field] = Value{}
		}
	}
	return out, nil
}

func (s KDEStore) WriteContext(ctx context.Context, field string, value Value) error {
	args := kdeArgs(field)
	if value.Present {
		args = append(args, value.text())
	} else {
		args = append(args, "--delete")
	}
	_, err := runDesktop(ctx, s.Runner, s.Writer, args)
	return err
}

// Notify asks running KDE applications to reload their proxy settings.
func (s KDEStore) Notify() { s.NotifyContext(context.Background()) }

// NotifyContext is Notify within ctx as well as desktopNotifyTimeout.
func (s KDEStore) NotifyContext(ctx context.Context) {
	// Best effort, and briefly: applications started later read the file anyway.
	ctx, cancel := context.WithTimeout(ctx, desktopNotifyTimeout)
	defer cancel()
	_, _ = s.Runner.Run(ctx, "dbus-send", []string{"--type=signal", "/KIO/Scheduler",
		"org.kde.KIO.Scheduler.reparseSlaveConfiguration", "string:"}, nil)
}

// DetectDesktop picks the proxy backend of the running desktop session. It
// returns a reason instead when there is none: a headless host, no session
// bus, or a desktop without a supported settings tool.
// The probe of the GNOME schema runs within desktopCommandTimeout and ctx:
// a hung gsettings makes capture unavailable instead of holding startup.
func DetectDesktop(ctx context.Context, env func(string) string, runner command.Runner) (Store, Schema, string) {
	if env("DISPLAY") == "" && env("WAYLAND_DISPLAY") == "" {
		return nil, Schema{}, "no graphical session (DISPLAY or WAYLAND_DISPLAY); use the local proxy port directly"
	}
	if env("DBUS_SESSION_BUS_ADDRESS") == "" {
		return nil, Schema{}, "no desktop session bus (DBUS_SESSION_BUS_ADDRESS); use the local proxy port directly"
	}
	if strings.Contains(strings.ToUpper(env("XDG_CURRENT_DESKTOP")), "KDE") {
		for _, version := range []string{"6", "5"} {
			read, readErr := runner.LookPath("kreadconfig" + version)
			write, writeErr := runner.LookPath("kwriteconfig" + version)
			if readErr == nil && writeErr == nil {
				return KDEStore{Runner: runner, Reader: read, Writer: write}, KDESchema, ""
			}
		}
		return nil, Schema{}, "KDE session without kreadconfig/kwriteconfig; use the local proxy port directly"
	}
	tool, err := runner.LookPath("gsettings")
	if err != nil {
		return nil, Schema{}, "no supported desktop proxy tool (gsettings or KDE kwriteconfig); use the local proxy port directly"
	}
	if env("GSETTINGS_BACKEND") == "memory" {
		return nil, Schema{}, "GSettings uses the memory backend, so proxy changes would not reach applications"
	}
	if _, err := runDesktop(ctx, runner, tool, []string{"list-keys", gnomeSchemaID}); err != nil {
		return nil, Schema{}, "the desktop has no " + gnomeSchemaID + " settings; use the local proxy port directly"
	}
	return GnomeStore{Runner: runner, Tool: tool}, GnomeSchema, ""
}
