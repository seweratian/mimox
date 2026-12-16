package shared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

const (
	dnsQueryTimeout = 6 * time.Second
	dnsQueryLimit   = 64 << 10
)

// Rules reads the rules the engine runs.
func (c Controller) Rules(ctx context.Context) ([]session.RuleInfo, error) {
	var raw struct {
		Rules []struct {
			session.RuleInfo
			Extra *struct {
				Disabled bool   `json:"disabled"`
				HitCount uint64 `json:"hitCount"`
			} `json:"extra"`
		} `json:"rules"`
	}
	if err := c.request(ctx, http.MethodGet, "/rules", nil, &raw); err != nil {
		return nil, err
	}
	rules := make([]session.RuleInfo, len(raw.Rules))
	for i, r := range raw.Rules {
		rules[i] = r.RuleInfo
		if r.Extra != nil {
			rules[i].Disabled, rules[i].HitCount = r.Extra.Disabled, r.Extra.HitCount
		}
	}
	return rules, nil
}

// DNSQuery asks the engine's own resolver. name is an ASCII domain and
// qtype a DNS type name; the caller validates both.
func (c Controller) DNSQuery(ctx context.Context, name, qtype string) (session.DNSResult, error) {
	ctx, cancel := context.WithTimeout(ctx, dnsQueryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/dns/query?"+url.Values{"name": {name}, "type": {qtype}}.Encode(), nil)
	if err != nil {
		return session.DNSResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	res, err := c.client.Do(req)
	if err != nil {
		return session.DNSResult{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, dnsQueryLimit+1))
	if err != nil {
		return session.DNSResult{}, err
	}
	if len(data) > dnsQueryLimit {
		return session.DNSResult{}, errors.New("mihomo DNS answer exceeds limit")
	}
	if res.StatusCode != http.StatusOK {
		// Only this exact message means no resolver; any other failure
		// text names upstream servers and stays inside.
		var failure struct {
			Message string `json:"message"`
		}
		if res.StatusCode == http.StatusInternalServerError && json.Unmarshal(data, &failure) == nil && failure.Message == "DNS section is disabled" {
			return session.DNSResult{}, session.ErrDNSDisabled
		}
		return session.DNSResult{}, StatusError(res.StatusCode)
	}
	type record struct {
		Name string `json:"name"`
		Type uint16 `json:"type"`
		TTL  uint32 `json:"TTL"`
		Data string `json:"data"`
	}
	var raw struct {
		Status                        int
		Answer, Authority, Additional []record
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return session.DNSResult{}, fmt.Errorf("invalid mihomo DNS answer: %w", err)
	}
	records := func(in []record) []session.DNSRecord {
		var out []session.DNSRecord
		for _, r := range in {
			out = append(out, session.DNSRecord(r))
		}
		return out
	}
	return session.DNSResult{Rcode: raw.Status, Answer: records(raw.Answer), Authority: records(raw.Authority), Additional: records(raw.Additional)}, nil
}
