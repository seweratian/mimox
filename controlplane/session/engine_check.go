package session

import (
	"regexp"
	"strings"
)

// EngineCheckError is a stock engine's own verdict on a rendered
// configuration: mihomo -t or Xray -test on the desktop ("preflight"), the
// linked core on Android ("validate"). Category names what the engine
// rejected, with the index it reported; SanitizedMessage keeps the engine's
// reason with every credential taken out, so that an unknown category
// still says why. Nothing in it carries the engine's raw output.
type EngineCheckError struct {
	Engine           string `json:"engine"`
	EngineVersion    string `json:"engineVersion"`
	ExitCode         int    `json:"exitCode"`
	Stage            string `json:"stage"`
	Category         string `json:"category"`
	SanitizedMessage string `json:"sanitizedMessage"`
	// Err is the cause (the process exit, the host's sanitized error), for
	// errors.Is and errors.As; its text never holds engine output.
	Err error `json:"-"`
}

func (e *EngineCheckError) Error() string {
	text := e.Engine + " configuration check: " + e.Category
	if e.SanitizedMessage != "" {
		text += ": " + e.SanitizedMessage
	}
	return text
}

func (e *EngineCheckError) Unwrap() error { return e.Err }

const redacted = "<redacted>"

// The credential keys a proxy, provider or controller definition can carry,
// in mihomo, Xray and sing-box spelling.
const secretKeys = `password|passwd|pwd|passphrase|private-key-passphrase|pass|psk|pre-shared-key|presharedkey|private-key|privatekey|secret|token|api-key|cookie|auth|auth-str|auth_str|obfs-password|uuid`

var (
	privateKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)`)
	uuidText   = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`)
	bearer     = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]+`)
	authHeader = regexp.MustCompile(`(?i)\b(authorization["']?\s*[:=]\s*["']?)(?:(?:basic|bearer|token)\s+)?[^\s,;"'}]+`)
	// An http(s) link's path and query: a subscription's token is as often
	// a path segment (/link/AbC123, /a65f97…) as a query parameter. The
	// scheme and host stay to say which source failed.
	linkPath = regexp.MustCompile(`(?i)\b(https?://[^/?#\s"'<>]+)[/?#][^\s"'<>]+`)
	// scheme://userinfo@ — user:pass, or a share link's UUID or password.
	userinfo = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^/?#@\s"'<>]+@`)
	// A share link that is one base64 blob (vmess://, ss://) holds the whole
	// node; a blob before an @ is userinfo, above.
	linkBlob = regexp.MustCompile(`(?i)\b((?:vmess|ssr?)://)[A-Za-z0-9+/_=-]{16,}`)
	// A subscription or provider URL's auth query parameter.
	queryAuth = regexp.MustCompile(`(?i)([?&](?:token|access_token|auth|key|apikey|api_key|secret|password|passwd|pwd|pass|sig|signature|uuid|sid|code)=)[^&#\s"'<>]+`)
	// key: value, key=value, "key":"value" in YAML, JSON or Go's %v.
	secretField = regexp.MustCompile(`(?i)((?:^|[\s{,;(\[])["']?(?:` + secretKeys + `)["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;}\])"'&]+)`)
)

// SanitizeEngineMessage takes out the six kinds of credential an engine
// message can echo: UUIDs, password fields, Token/Bearer values, URL
// credentials (user:pass@, a base64 share link), private keys and a
// subscription link's path and query, where its token sits. Everything else
// — the stage, the index, the type, the host — is left as the engine wrote
// it. Running it twice changes nothing.
func SanitizeEngineMessage(raw string) string {
	s := privateKey.ReplaceAllString(raw, "<private-key>")
	s = authHeader.ReplaceAllString(s, "${1}"+redacted)
	s = bearer.ReplaceAllString(s, "${1} "+redacted)
	s = linkPath.ReplaceAllString(s, "${1}/"+redacted)
	s = userinfo.ReplaceAllString(s, "${1}"+redacted+"@")
	s = linkBlob.ReplaceAllString(s, "${1}"+redacted)
	s = queryAuth.ReplaceAllString(s, "${1}"+redacted)
	s = secretField.ReplaceAllStringFunc(s, func(m string) string {
		parts := secretField.FindStringSubmatch(m)
		if parts[2] == redacted {
			return m
		}
		return parts[1] + redacted
	})
	return uuidText.ReplaceAllString(s, redacted)
}

// resanitize runs the current redaction over every message a journal
// keeps, so a credential that an earlier version's rules let through is
// gone once the journal is opened and saved again.
func resanitize(s *State) {
	fault := func(f *Fault) {
		if f != nil {
			f.Message = SanitizeEngineMessage(f.Message)
		}
	}
	resources := func(r *Resources) {
		for _, fact := range []*ResourceFact{&r.Core, &r.Capture, r.Privileged} {
			if fact != nil && fact.Reason != nil {
				fact.Reason.Message = SanitizeEngineMessage(fact.Reason.Message)
			}
		}
	}
	fault(s.Fault)
	resources(&s.Resources)
	for i := range s.Records {
		r := &s.Records[i].Receipt
		fault(r.Failure)
		fault(r.RecoveryFailure)
		resources(&r.Resources)
	}
}

// Clip cuts text to at most n bytes without splitting a UTF-8 sequence.
func Clip(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[:n], "")
}
