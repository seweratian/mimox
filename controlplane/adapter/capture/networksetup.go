package capture

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/adapter/command"
	"github.com/seweratian/mimox/controlplane/session"
)

// NetworkSetup is macOS's per-service proxy tool.
const NetworkSetup = "/usr/sbin/networksetup"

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
// "off" or "on HOST:PORT" (", auth" when authenticated); PAC is "off" or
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
			target := Text(fmt.Sprintf("on 127.0.0.1:%d", port))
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
				case value == "off":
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
func DiscoverNetworkServices(runner command.Runner) ([]string, error) {
	out, err := runner.Run(context.Background(), NetworkSetup, []string{"-listallnetworkservices"}, nil)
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

func (s NetworkSetupStore) Read() (Snapshot, error) {
	out := make(Snapshot, len(s.Services)*len(macKinds))
	for _, service := range s.Services {
		for _, kind := range macKinds {
			value, err := s.get(service, kind)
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

func (s NetworkSetupStore) get(service, kind string) (string, error) {
	raw, err := s.Runner.Run(context.Background(), NetworkSetup, []string{macGetters[kind], service}, nil)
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
	if enabled == "No" {
		return "off", nil
	}
	if kind == "pac" {
		return "on " + fields["URL"], nil
	}
	port, err := strconv.Atoi(fields["Port"])
	if err != nil || fields["Server"] == "" {
		return "", fmt.Errorf("unexpected networksetup output %q", firstLine(text))
	}
	value := fmt.Sprintf("on %s:%d", fields["Server"], port)
	if fields["Authenticated Proxy Enabled"] == "1" {
		value += ", auth"
	}
	return value, nil
}

var macSetters = map[string][2]string{
	"web":       {"-setwebproxy", "-setwebproxystate"},
	"secureweb": {"-setsecurewebproxy", "-setsecurewebproxystate"},
	"socks":     {"-setsocksfirewallproxy", "-setsocksfirewallproxystate"},
	"pac":       {"-setautoproxyurl", "-setautoproxystate"},
}

func (s NetworkSetupStore) Write(field string, value Value) error {
	service, kind := splitMacField(field)
	text := value.text()
	var args []string
	switch {
	case kind == "bypass":
		domains := strings.Fields(text)
		if len(domains) == 0 {
			domains = []string{"Empty"}
		}
		args = append([]string{"-setproxybypassdomains", service}, domains...)
	case text == "off":
		args = []string{macSetters[kind][1], service, "off"}
	case kind == "pac" && strings.HasPrefix(text, "on "):
		args = []string{macSetters[kind][0], service, strings.TrimPrefix(text, "on ")}
	case strings.HasPrefix(text, "on ") && !strings.HasSuffix(text, ", auth"):
		host, port, ok := strings.Cut(strings.TrimPrefix(text, "on "), ":")
		if !ok {
			return fmt.Errorf("invalid %s value %q", field, text)
		}
		args = []string{macSetters[kind][0], service, host, port}
	default:
		return fmt.Errorf("cannot write %s value %q", field, text)
	}
	out, err := s.Runner.Run(context.Background(), NetworkSetup, args, nil)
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
