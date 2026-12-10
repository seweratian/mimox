package capture

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/command"
	"github.com/seweratian/mimox/controlplane/session"
)

// NetworkSetup is macOS's per-service proxy tool.
const NetworkSetup = "/usr/sbin/networksetup"

// networksetupTimeout bounds each networksetup call and networksetupBudget
// a whole read or write of every service, so a hung tool fails the session
// command instead of blocking the coordinator, however many services there
// are. The caller's context bounds both. Variables only so tests can
// shorten them.
var (
	networksetupTimeout = 5 * time.Second
	networksetupBudget  = 15 * time.Second
)

func runNetworkSetup(ctx context.Context, runner command.Runner, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("networksetup %s: %w", args[0], err)
	}
	call, cancel := context.WithTimeout(ctx, networksetupTimeout)
	defer cancel()
	out, err := runner.Run(call, NetworkSetup, args, nil)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("networksetup %s: %w", args[0], err)
	}
	if call.Err() != nil {
		return nil, fmt.Errorf("networksetup %s did not finish within %s: %w", args[0], networksetupTimeout, call.Err())
	}
	return out, err
}

// macOS proxy kinds, per network service, in write order. The bypass list
// and PAC switch are written before the proxies that turn capture on.
var macKinds = []string{"bypass", "pac", "web", "secureweb", "socks"}

// macBypass keeps loopback, link-local and private ranges direct.
var macBypass = []string{"127.0.0.1", "::1", "localhost", "*.local", "169.254/16", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}

// Text is a value of a text-based settings backend (macOS, GNOME, KDE).
func Text(s string) Value { return Value{Present: true, Type: TypeSZ, Data: []byte(s)} }

func (v Value) text() string {
	if !v.Present {
		return ""
	}
	return string(v.Data)
}

// macField names one proxy kind of one network service.
func macField(service, kind string) string { return service + "/" + kind }

func splitMacField(field string) (service, kind string) {
	if cut := strings.LastIndexByte(field, '/'); cut >= 0 {
		return field[:cut], field[cut+1:]
	}
	return "", field
}

// NetworkSetupSchema covers the given network services. Each proxy value is
// "on HOST:PORT", or "off HOST:PORT" for a switched-off proxy that keeps a
// server, or "off" (", auth" appended when authenticated); HOST:PORT is in
// net.JoinHostPort form, so an IPv6 server is bracketed. PAC is "off" or
// "on URL"; the bypass list is newline-separated.
func NetworkSetupSchema(services []string) Schema {
	fields := make([]string, 0, len(services)*len(macKinds))
	for _, service := range services {
		for _, kind := range macKinds {
			fields = append(fields, macField(service, kind))
		}
	}
	return Schema{
		Fields: fields,
		Desired: func(port int) Snapshot {
			out := make(Snapshot, len(fields))
			target := Text("on " + net.JoinHostPort(loopback, strconv.Itoa(port)))
			for _, service := range services {
				out[macField(service, "bypass")] = Text(strings.Join(macBypass, "\n"))
				out[macField(service, "pac")] = Text("off")
				for _, kind := range []string{"web", "secureweb", "socks"} {
					out[macField(service, kind)] = target
				}
			}
			return out
		},
		State: func(s Snapshot) (string, string) {
			state, target := session.ResourceOff, ""
			for _, field := range fields {
				_, kind := splitMacField(field)
				if kind == "bypass" {
					continue
				}
				value := s[field].text()
				switch {
				case value == "off" || strings.HasPrefix(value, "off "):
				case strings.HasPrefix(value, "on "):
					if state == session.ResourceOff {
						state, target = session.ResourceOn, strings.TrimSuffix(strings.TrimPrefix(value, "on "), ", auth")
					}
				default:
					return session.ResourceUnknown, ""
				}
			}
			return state, target
		},
		Precheck: func(s Snapshot) error {
			for _, field := range fields {
				if strings.HasSuffix(s[field].text(), ", auth") {
					return fmt.Errorf("%s uses an authenticated proxy that MimoX could not restore", field)
				}
			}
			return nil
		},
	}
}

// DiscoverNetworkServices lists the enabled macOS network services.
func DiscoverNetworkServices(ctx context.Context, runner command.Runner) ([]string, error) {
	out, err := runNetworkSetup(ctx, runner, "-listallnetworkservices")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var services []string
	for i, line := range lines {
		line = strings.TrimSpace(line)
		// The first line explains the asterisk; starred services are disabled.
		if i == 0 && strings.Contains(line, "asterisk") || line == "" || strings.HasPrefix(line, "*") {
			continue
		}
		services = append(services, line)
	}
	if len(services) == 0 {
		return nil, errors.New("no enabled network service")
	}
	return services, nil
}

// NetworkSetupStore reads and writes macOS proxy settings per service.
type NetworkSetupStore struct {
	Runner   command.Runner
	Services []string
}

func (s NetworkSetupStore) Read() (Snapshot, error) { return s.ReadContext(context.Background()) }

func (s NetworkSetupStore) Write(field string, value Value) error {
	return s.WriteContext(context.Background(), field, value)
}

// ReadContext reads every service within networksetupBudget and ctx.
func (s NetworkSetupStore) ReadContext(ctx context.Context) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, networksetupBudget)
	defer cancel()
	out := make(Snapshot, len(s.Services)*len(macKinds))
	for _, service := range s.Services {
		for _, kind := range macKinds {
			value, err := s.get(ctx, service, kind)
			if err != nil {
				return nil, fmt.Errorf("read %s proxy of %q: %w", kind, service, err)
			}
			out[macField(service, kind)] = Text(value)
		}
	}
	return out, nil
}

var macGetters = map[string]string{
	"web": "-getwebproxy", "secureweb": "-getsecurewebproxy", "socks": "-getsocksfirewallproxy",
	"pac": "-getautoproxyurl", "bypass": "-getproxybypassdomains",
}

func (s NetworkSetupStore) get(ctx context.Context, service, kind string) (string, error) {
	raw, err := runNetworkSetup(ctx, s.Runner, macGetters[kind], service)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(raw))
	if strings.Contains(text, "Error") || strings.Contains(text, "not a recognized network service") {
		return "", errors.New(firstLine(text))
	}
	if kind == "bypass" {
		if strings.HasPrefix(text, "There aren't any bypass domains") {
			return "", nil
		}
		return text, nil
	}
	fields := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if key, value, ok := strings.Cut(line, ":"); ok {
			fields[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	enabled, ok := fields["Enabled"]
	if !ok || enabled != "Yes" && enabled != "No" {
		return "", fmt.Errorf("unexpected networksetup output %q", firstLine(text))
	}
	if kind == "pac" {
		// MimoX only ever switches PAC off and never rewrites its URL, so
		// a switched-off URL needs no record.
		if enabled == "No" {
			return "off", nil
		}
		return "on " + fields["URL"], nil
	}
	server := strings.Trim(fields["Server"], "[]")
	port, err := strconv.Atoi(fields["Port"])
	hostPort := net.JoinHostPort(server, strconv.Itoa(port))
	if enabled == "No" && (server == "" || port == 0 || hostPort == parked) {
		// No server to keep. networksetup cannot clear one, so the server
		// MimoX parks a proxy on (see Write) counts as none.
		return "off", nil
	}
	if err != nil || server == "" || port < 1 || port > 65535 {
		return "", fmt.Errorf("unexpected networksetup output %q", firstLine(text))
	}
	value := "on " + hostPort
	if enabled == "No" {
		// Kept, loopback ones too, so a release writes the user's own
		// server back, not MimoX's.
		value = "off " + hostPort
	}
	if fields["Authenticated Proxy Enabled"] == "1" {
		value += ", auth"
	}
	return value, nil
}

const loopback = "127.0.0.1"

// parked is where a proxy restored to "off" is left: networksetup cannot
// clear a server, and port 1 (tcpmux) is no proxy anyone runs.
var parked = net.JoinHostPort(loopback, "1")

// splitServer parses the HOST:PORT of an "on " or "off " value.
func splitServer(field, text string) (host, port string, err error) {
	host, port, err = net.SplitHostPort(text)
	if err != nil || host == "" {
		return "", "", fmt.Errorf("invalid %s server %q", field, text)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", "", fmt.Errorf("invalid %s port %q", field, text)
	}
	return host, port, nil
}

var macSetters = map[string][2]string{
	"web":       {"-setwebproxy", "-setwebproxystate"},
	"secureweb": {"-setsecurewebproxy", "-setsecurewebproxystate"},
	"socks":     {"-setsocksfirewallproxy", "-setsocksfirewallproxystate"},
	"pac":       {"-setautoproxyurl", "-setautoproxystate"},
}

// WriteContext writes one field within networksetupBudget and ctx.
func (s NetworkSetupStore) WriteContext(ctx context.Context, field string, value Value) error {
	ctx, cancel := context.WithTimeout(ctx, networksetupBudget)
	defer cancel()
	service, kind := splitMacField(field)
	text := value.text()
	var args []string
	switch {
	case kind != "pac" && kind != "bypass" && strings.HasPrefix(text, "off ") && !strings.HasSuffix(text, ", auth"):
		// Setting a server also switches it on: write the user's server,
		// then switch it off at once. Both must succeed.
		host, port, err := splitServer(field, strings.TrimPrefix(text, "off "))
		if err != nil {
			return err
		}
		if err := s.run(ctx, macSetters[kind][0], service, host, port); err != nil {
			return errors.Join(err, s.run(ctx, macSetters[kind][1], service, "off"))
		}
		return s.run(ctx, macSetters[kind][1], service, "off")
	case kind == "bypass":
		domains := strings.Fields(text)
		if len(domains) == 0 {
			domains = []string{"Empty"}
		}
		args = append([]string{"-setproxybypassdomains", service}, domains...)
	case text == "off" && kind != "pac":
		// "off" keeps no server, but networksetup cannot clear one: any
		// server left behind, MimoX's own included, would read back as
		// "off HOST:PORT". Park it, which reads as none, then switch it off.
		current, err := s.get(ctx, service, kind)
		if err != nil {
			return err
		}
		if current != "off" {
			if err := s.run(ctx, macSetters[kind][0], service, loopback, "1"); err != nil {
				return errors.Join(err, s.run(ctx, macSetters[kind][1], service, "off"))
			}
		}
		args = []string{macSetters[kind][1], service, "off"}
	case text == "off":
		args = []string{macSetters[kind][1], service, "off"}
	case kind == "pac" && strings.HasPrefix(text, "on "):
		args = []string{macSetters[kind][0], service, strings.TrimPrefix(text, "on ")}
	case strings.HasPrefix(text, "on ") && !strings.HasSuffix(text, ", auth"):
		host, port, err := splitServer(field, strings.TrimPrefix(text, "on "))
		if err != nil {
			return err
		}
		args = []string{macSetters[kind][0], service, host, port}
	default:
		return fmt.Errorf("cannot write %s value %q", field, text)
	}
	return s.run(ctx, args...)
}

func (s NetworkSetupStore) run(ctx context.Context, args ...string) error {
	out, err := runNetworkSetup(ctx, s.Runner, args...)
	if err != nil {
		return err
	}
	// networksetup reports failures such as missing rights on stdout,
	// sometimes with exit status 0; a successful set prints nothing.
	if text := strings.TrimSpace(string(out)); text != "" {
		return errors.New(firstLine(text))
	}
	return nil
}

// Notify is not needed: networksetup applies changes immediately.
func (NetworkSetupStore) Notify() {}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if len(line) > 200 {
		line = line[:200]
	}
	return line
}
