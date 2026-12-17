package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ChainDNSKey is the node setting that resolves a chained node's server
// names through its front proxy: {enabled, nameservers?: [{url,
// tls-name?}]}. Only a node's user patch is trusted to hold it; the
// compiler turns it into proxy-server-nameserver-policy entries and never
// emits the key itself.
const ChainDNSKey = "x-mimox-chain-dns"

// MaxChainDNSNameservers bounds the DoH upstreams of one setting.
const MaxChainDNSNameservers = 4

var hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// CheckChainDNS is the one check of a chain DNS setting, on every path
// that writes it and again when the compiler reads it. Upstreams are
// https URLs to an IP literal with a path and nothing else, so resolving
// them never needs the local DNS; tls-name only names the certificate.
func CheckChainDNS(v any) error {
	setting, ok := v.(Config)
	if !ok {
		return errors.New(ChainDNSKey + " must be a mapping")
	}
	for key := range setting {
		if key != "enabled" && key != "nameservers" {
			return fmt.Errorf("%s has an unknown field %s", ChainDNSKey, key)
		}
	}
	if _, ok := setting["enabled"].(bool); !ok {
		return errors.New(ChainDNSKey + " enabled must be a boolean")
	}
	raw, present := setting["nameservers"]
	if !present {
		return nil
	}
	list, ok := raw.([]any)
	if !ok || len(list) < 1 || len(list) > MaxChainDNSNameservers {
		return fmt.Errorf("%s nameservers must list 1 to %d upstreams", ChainDNSKey, MaxChainDNSNameservers)
	}
	for i, item := range list {
		if err := checkChainDNSUpstream(item); err != nil {
			return fmt.Errorf("%s nameservers %d: %w", ChainDNSKey, i+1, err)
		}
	}
	return nil
}

func checkChainDNSUpstream(v any) error {
	ns, ok := v.(Config)
	if !ok {
		return errors.New("must be a mapping")
	}
	for key := range ns {
		if key != "url" && key != "tls-name" {
			return fmt.Errorf("unknown field %s", key)
		}
	}
	raw, ok := ns["url"].(string)
	if !ok || raw == "" || strings.ContainsAny(raw, "#? \t\r\n") {
		return errors.New("url must be an https URL without query or fragment")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("url must be an https URL without user, query or fragment")
	}
	host := u.Hostname()
	if addr, err := netip.ParseAddr(host); err != nil || addr.Zone() != "" || addr.Is6() != strings.HasPrefix(u.Host, "[") {
		return errors.New("url host must be an IPv4 or [IPv6] address")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errors.New("url port must be between 1 and 65535")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return errors.New("url port must be between 1 and 65535")
	}
	if u.Path == "" || u.Path == "/" {
		return errors.New("url must have a path")
	}
	if raw, present := ns["tls-name"]; present {
		name, ok := raw.(string)
		if !ok || !dnsHostName(name) {
			return errors.New("tls-name must be a DNS host name")
		}
	}
	return nil
}

// dnsHostName accepts a plain host name: letters, digits and inner
// hyphens in labels, no wildcard, no trailing dot, never an IP address.
func dnsHostName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	labels := strings.Split(strings.ToLower(name), ".")
	for _, label := range labels {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	// An all-numeric last label reads as an address, not a name.
	_, err := strconv.Atoi(labels[len(labels)-1])
	return err != nil
}

// SplitChainDNS takes a chain DNS setting out of a spec the user filled
// in, before anything decides an engine from it: the spec without the key
// and the checked setting as a user patch, nil when it has none.
func SplitChainDNS(spec Config) (Config, Config, error) {
	raw, present := spec[ChainDNSKey]
	if !present {
		return spec, nil, nil
	}
	rest := WithoutChainDNS(spec)
	if raw == nil {
		return rest, nil, nil
	}
	if err := CheckChainDNS(raw); err != nil {
		return nil, nil, err
	}
	return rest, Config{ChainDNSKey: raw}, nil
}

// WithoutChainDNS is spec without the chain DNS setting, a copy when it
// had one; spec itself is never changed.
func WithoutChainDNS(spec Config) Config {
	if _, present := spec[ChainDNSKey]; !present {
		return spec
	}
	out := maps.Clone(spec)
	delete(out, ChainDNSKey)
	return out
}

// userChain is the write-time test for a chain the user built: the user
// patch adds a front proxy or a dialer-proxy, or an own node has either.
// A subscription's own chain never counts.
func userChain(source string, spec, patch Config) bool {
	effective := MergePatch(spec, patch)
	switch {
	case patch[FrontProxyKey] != nil || source == "user" && effective[FrontProxyKey] != nil:
		return true
	case strings.TrimSpace(configString(patch, "dialer-proxy")) != "":
		return true
	}
	return source == "user" && strings.TrimSpace(configString(effective, "dialer-proxy")) != ""
}

// withChainDNSDefault is the patch a write stores: a chain the user built
// whose patch has no setting yet gets {enabled: true}; an existing
// setting, true or false, is the user's and is left alone.
func withChainDNSDefault(source string, spec, patch Config) Config {
	if patch[ChainDNSKey] != nil || !userChain(source, spec, patch) {
		return patch
	}
	out := maps.Clone(patch)
	if out == nil {
		out = Config{}
	}
	out[ChainDNSKey] = Config{"enabled": true}
	return out
}

// settleChainDNS reads node id in tx and returns patch with the default
// setting a write of it to that node stores.
func settleChainDNS(ctx context.Context, tx *sql.Tx, id int64, patch Config) (Config, error) {
	var source string
	var spec *string
	if err := tx.QueryRowContext(ctx, `SELECT source,mihomo_spec FROM nodes WHERE id=?`, id).Scan(&source, &spec); err != nil {
		return nil, err
	}
	if spec == nil {
		return patch, nil
	}
	native, err := decodeConfig(*spec)
	if err != nil {
		return nil, fmt.Errorf("decode node %d: %w", id, err)
	}
	return withChainDNSDefault(source, native, patch), nil
}

// storeChainDNSDefault writes the default setting to node id when its
// stored patch needs one. ArchiveNode and the upgrade in OpenStore use it.
func storeChainDNSDefault(ctx context.Context, tx *sql.Tx, id int64) error {
	var raw *string
	if err := tx.QueryRowContext(ctx, `SELECT user_patch FROM nodes WHERE id=?`, id).Scan(&raw); err != nil {
		return err
	}
	var patch Config
	if raw != nil {
		var err error
		if patch, err = decodeConfig(*raw); err != nil {
			return fmt.Errorf("decode node %d patch: %w", id, err)
		}
	}
	settled, err := settleChainDNS(ctx, tx, id, patch)
	if err != nil || settled[ChainDNSKey] == nil || patch[ChainDNSKey] != nil {
		return err
	}
	value, err := optionalConfig(settled)
	if err != nil {
		return err
	}
	return changeRow(ctx, tx, `UPDATE nodes SET user_patch=? WHERE id=?`, value, id)
}

// upgradeChainDNS gives every chain the user built before the setting
// existed the {enabled: true} it had implicitly. Every later write that
// makes a user chain stores the setting itself, so the scan is idempotent
// and needs no marker. LIKE only narrows the rows; userChain decides.
func upgradeChainDNS(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM nodes WHERE mihomo_spec IS NOT NULL
        AND (user_patch LIKE '%"dialer-proxy"%' OR user_patch LIKE '%"x-front-proxy"%'
             OR source='user' AND (mihomo_spec LIKE '%"dialer-proxy"%' OR mihomo_spec LIKE '%"x-front-proxy"%'))`)
	if err != nil {
		return fmt.Errorf("find chains to upgrade: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if err := storeChainDNSDefault(ctx, tx, id); err != nil {
			return fmt.Errorf("upgrade chain DNS of node %d: %w", id, err)
		}
	}
	return nil
}
