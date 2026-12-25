package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The six credential kinds redacted from a check error, each as an engine or a wrapper writes it.
var credentialCases = []struct {
	kind, raw, secret, keep string
}{
	{"uuid", `proxy 2: vless: invalid flow for 1b671a64-40d5-491e-99b0-da01ff1f3341`, "1b671a64-40d5-491e-99b0-da01ff1f3341", "proxy 2: vless: invalid flow"},
	{"password field yaml", `proxy 0: ss: cipher aes-128-gcm: password: hunter2-secret, port: 443`, "hunter2-secret", "port: 443"},
	{"password field json", `{"type":"trojan","password":"tr0jan-secret","server":"node.invalid"}`, "tr0jan-secret", `"server":"node.invalid"`},
	{"password field quoted spaces", `password: "pass with spaces" server: h.invalid`, "pass with spaces", "server: h.invalid"},
	{"private-key field", `wireguard: private-key: aGVsbG8tcHJpdmF0ZS1rZXktYmFzZTY0PQ==, mtu: 1280`, "aGVsbG8tcHJpdmF0ZS1rZXktYmFzZTY0PQ==", "mtu: 1280"},
	{"bearer token", `fetch provider: 401: Bearer eyJhbGciOiJIUzI1NiJ9.e30.c2ln rejected`, "eyJhbGciOiJIUzI1NiJ9.e30.c2ln", "fetch provider: 401"},
	{"authorization basic", `header Authorization: Basic dXNlcjpwYXNz failed`, "dXNlcjpwYXNz", "failed"},
	{"token field", `controller token=s3cr3t-token-value rejected`, "s3cr3t-token-value", "rejected"},
	{"url credentials", `parse proxy provider P error: Get "https://alice:wonder1and@sub.example.com/list": EOF`, "alice:wonder1and", "sub.example.com/"},
	{"share link userinfo", `cannot parse trojan://tr0jan-pass@node.example.com:443?sni=a#n`, "tr0jan-pass", "node.example.com:443"},
	{"vmess link blob", `cannot parse vmess://eyJhZGQiOiJub2RlLmludmFsaWQiLCJpZCI6InNlY3JldCJ9 in line 3`, "eyJhZGQiOiJub2RlLmludmFsaWQi", "in line 3"},
	{"ss link blob", `cannot parse ss://YWVzLTEyOC1nY206aHVudGVyMkBub2RlLmludmFsaWQ6NDQz#n`, "YWVzLTEyOC1nY206aHVudGVyMk", "#n"},
	{"plugin parameters", `plugin: obfs;pwd=plug1n-secret;host=a.invalid`, "plug1n-secret", "host=a.invalid"},
	{"api key", `header api-key: k3y-secret rejected`, "k3y-secret", "rejected"},
	{"private key pem", "tls: -----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIBnXc2VjcmV0\n-----END EC PRIVATE KEY----- bad", "MHcCAQEEIBnXc2VjcmV0", "tls:"},
	{"subscription query auth", `Get "https://sub.example.com/api/v1/client/subscribe?token=9f8e7d6c5b4a&flag=meta": timeout`, "9f8e7d6c5b4a", `sub.example.com/<redacted>": timeout`},
	{"subscription path token", `initial proxy provider sub error: Get "https://209bc255670dd31a.example.vip/a65f975fb7d2c3af": EOF`, "a65f975fb7d2c3af", `example.vip/<redacted>": EOF`},
	{"subscription link path", `fetch https://air.example.com/link/AbCdEf123456?clash=1 failed`, "AbCdEf123456", "air.example.com/<redacted> failed"},
	{"ssh passphrase", `proxy 2: ssh: private-key-passphrase: hunter2 invalid`, "hunter2", "invalid"},
}

func TestSanitizeEngineMessageCoversTheSixCredentialKinds(t *testing.T) {
	var combined []string
	for _, c := range credentialCases {
		t.Run(c.kind, func(t *testing.T) {
			got := SanitizeEngineMessage(c.raw)
			if strings.Contains(got, c.secret) {
				t.Fatalf("%q kept %q", got, c.secret)
			}
			if !strings.Contains(got, c.keep) {
				t.Fatalf("%q lost %q", got, c.keep)
			}
			if again := SanitizeEngineMessage(got); again != got {
				t.Fatalf("not idempotent: %q then %q", got, again)
			}
		})
		combined = append(combined, c.raw)
	}
	all := SanitizeEngineMessage(strings.Join(combined, "\n"))
	for _, c := range credentialCases {
		if strings.Contains(all, c.secret) || !strings.Contains(all, c.keep) {
			t.Errorf("combined: %s secret kept or context lost", c.kind)
		}
	}
	// What is not a credential stays: a stage, an index, a type, a host.
	for _, plain := range []string{
		"proxy group[3]: Main: 'Missing' not found",
		"rules[12] [DOMAIN,example.com,Nowhere] error: proxy [Nowhere] not found",
		"basic authentication failed for node.example.com:8443",
		"DNS NameServer[0] format error: tls://dns.example.com:853",
	} {
		if got := SanitizeEngineMessage(plain); got != plain {
			t.Errorf("changed a plain message: %q -> %q", plain, got)
		}
	}
}

// A credential reaches the fault however the error was wrapped, once or
// many times, joined or nested, and errors.Is / errors.As still see through.
func TestFaultRedactsEveryWrappedEngineError(t *testing.T) {
	for _, c := range credentialCases {
		check := &EngineCheckError{Engine: "mihomo", EngineVersion: "v1.19.34", ExitCode: 1, Stage: "preflight",
			Category: "rejected", SanitizedMessage: SanitizeEngineMessage(c.raw), Err: context.DeadlineExceeded}
		raw := errors.New(c.raw) // a cause some wrapper kept in full
		wrapped := []error{
			fmt.Errorf("prepare: %w", check),
			fmt.Errorf("switch: %w", fmt.Errorf("prepare: %w: %v", check, raw)),
			errors.Join(fmt.Errorf("restore: %w", raw), fmt.Errorf("prepare: %w", check)),
			fmt.Errorf("again %v; %v; %w", raw, raw, check),
		}
		for i, err := range wrapped {
			fault := makeFault("DeployFailed", "prepare", err)
			if strings.Contains(fault.Message, c.secret) {
				t.Errorf("%s/%d: fault kept %q: %q", c.kind, i, c.secret, fault.Message)
			}
			var got *EngineCheckError
			if !errors.As(err, &got) || got != check || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s/%d: errors.As/Is lost the check error", c.kind, i)
			}
		}
	}
	if long := makeFault("DeployFailed", "prepare", errors.New(strings.Repeat("界", 1000))); len(long.Message) > 2048 || !strings.HasSuffix(long.Message, "界") {
		t.Fatalf("clipped fault is %d bytes or splits a rune", len(long.Message))
	}
}

func TestEngineCheckErrorText(t *testing.T) {
	err := &EngineCheckError{Engine: "mihomo", Stage: "preflight", Category: "group[0]", SanitizedMessage: "proxy group[0]: G: 'Missing' not found"}
	if got := err.Error(); got != "mihomo configuration check: group[0]: proxy group[0]: G: 'Missing' not found" {
		t.Fatal(got)
	}
}

// A journal an earlier version wrote, its messages redacted by rules that
// let a link's path and an SSH passphrase through: once opened, neither
// Inspect, Result nor the journal saved again holds them, and a second
// start keeps it so.
func TestOpenRedactsTheMessagesOfAnOlderJournal(t *testing.T) {
	const token, passphrase = "a65f975fb7d2c3af", "hunter2"
	old := `{"generation":"3","status":"idle",
"fault":{"code":"StartFailed","stage":"activate","message":"initial proxy provider sub error: Get \"https://209bc.example.vip/` + token + `\": EOF"},
"resources":{"core":{"requested":false,"observed":"off","owner":"none"},
 "systemProxy":{"requested":false,"observed":"unavailable","owner":"none","reason":{"code":"X","stage":"apply","message":"ssh: private-key-passphrase: ` + passphrase + `"}}},
"records":[{"digest":"d","receipt":{"clientId":"c","requestId":"r","command":"start","status":"failed","generation":"3","catalogEpoch":"0",
 "failure":{"code":"PrepareFailed","stage":"prepare","message":"fetch https://air.example.com/link/` + token + `"},
 "recoveryFailure":{"code":"RecoverFailed","stage":"recover","message":"private-key-passphrase: ` + passphrase + `"},
 "capabilities":{},"resources":{"core":{"requested":false,"observed":"off","owner":"none","reason":{"code":"Y","stage":"stop","message":"Get https://h.example/` + token + `"}},"systemProxy":{"requested":false,"observed":"off","owner":"none"}}}}]}`
	j := &memoryJournal{}
	if err := json.Unmarshal([]byte(old), &j.state); err != nil {
		t.Fatal(err)
	}
	leaks := func(where string, v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), token) || strings.Contains(string(data), passphrase) {
			t.Fatalf("%s keeps a credential: %s", where, data)
		}
	}
	for start := range 2 {
		c, err := Open(t.Context(), j, &fakeEngine{}, func(ctx context.Context) (int64, error) { return 0, ctx.Err() },
			func(context.Context, int64) (Candidate, error) { return Candidate{}, nil }, &fakePersister{}, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := c.Inspect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := c.Result(t.Context(), "c", "r", 0)
		if err != nil || receipt.Failure == nil || receipt.Failure.Code != "PrepareFailed" ||
			receipt.Failure.Message != "fetch https://air.example.com/<redacted>" {
			t.Fatalf("start %d: result = %+v, %v", start, receipt.Failure, err)
		}
		leaks("inspect", snap)
		leaks("result", receipt)
		leaks("journal", j.state)
		_ = c.Shutdown(t.Context())
	}
}
