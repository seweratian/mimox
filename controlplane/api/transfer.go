package api

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"
)

const metadataLimit = 1 << 20

var errTransfer = errors.New("invalid upstream response")
var errTransferSize = errors.New("transfer exceeds size limit")

// Exclude special-use ranges that IsGlobalUnicast and IsPrivate leave in,
// including transition networks and the Azure platform virtual address.
var reservedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func transferIP(a netip.Addr) bool {
	if a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || (a.Is6() && a.As16()[0]>>5 != 1) {
		return false
	}
	for _, p := range reservedNetworks {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// lookupTransfer resolves a name for a transfer. Behind TUN the system's DNS
// answers with the engine's fake addresses, which say nothing about where the
// name leads, so the running engine is asked for the real ones. checkedDial
// holds its answers to the same rules.
func (s *Server) lookupTransfer(system lookupIP) lookupIP {
	return func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		ips, err := system(ctx, network, host)
		if err != nil || !slices.ContainsFunc(ips, func(ip netip.Addr) bool { return fakeRange.Contains(ip.Unmap()) }) {
			return ips, err
		}
		return s.engineLookup(ctx, host)
	}
}

func (s *Server) engineLookup(ctx context.Context, host string) ([]netip.Addr, error) {
	diagnostics, ok := s.runtime.(RuntimeDiagnostics)
	if !ok || s.coordinator == nil {
		return nil, errTransfer
	}
	snap, err := s.coordinator.Inspect(ctx)
	if err != nil || !runtimeLive(snap) {
		return nil, errTransfer
	}
	for _, qtype := range []string{"A", "AAAA"} {
		res, err := diagnostics.DNSQuery(ctx, snap.Active.ID, host, qtype)
		if err != nil {
			return nil, err
		}
		var ips []netip.Addr
		for _, record := range res.Answer {
			// The answer may also hold the CNAMEs on the way.
			if ip, err := netip.ParseAddr(record.Data); err == nil {
				ips = append(ips, ip)
			}
		}
		if len(ips) > 0 {
			return ips, nil
		}
	}
	return nil, errTransfer
}

type lookupIP func(context.Context, string, string) ([]netip.Addr, error)
type dialIP func(context.Context, string, string) (net.Conn, error)

// Validate every answer and dial only an already checked literal. Keep the
// original hostname on the request for certificate and Host validation.
func checkedDial(lookup lookupIP, dial dialIP) dialIP {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, errTransfer
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ips, err := lookup(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errTransfer
		}
		for _, ip := range ips {
			if !transferIP(ip) {
				return nil, errTransfer
			}
		}
		for _, ip := range ips {
			conn, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, errTransfer
	}
}

// transferIdle is how long a transfer may go without moving a byte.
const transferIdle = time.Minute

// idleConn ends a connection on which nothing moved for idle, in either
// direction: while a file goes up, the answer to it is still being waited for.
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(b []byte) (int, error) {
	_ = c.SetDeadline(time.Now().Add(c.idle))
	return c.Conn.Read(b)
}

func (c idleConn) Write(b []byte) (int, error) {
	_ = c.SetDeadline(time.Now().Add(c.idle))
	return c.Conn.Write(b)
}

func idleDial(dial dialIP) dialIP {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return idleConn{conn, transferIdle}, nil
	}
}

func (s *Server) transferClient(github bool) *http.Client {
	tr := s.transferTransport
	if tr == nil {
		d := net.Dialer{Timeout: 6 * time.Second}
		tr = &http.Transport{
			DialContext:        idleDial(checkedDial(s.lookupTransfer(net.DefaultResolver.LookupNetIP), d.DialContext)),
			TLSClientConfig:    &tls.Config{MinVersion: tls.VersionTLS12},
			DisableCompression: true, DisableKeepAlives: true,
			TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		}
	}
	return &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		u := req.URL
		if github && len(via) <= 3 && u.Scheme == "https" && u.User == nil && (u.Host == "release-assets.githubusercontent.com" || u.Host == "objects.githubusercontent.com") {
			return nil
		}
		return http.ErrUseLastResponse
	}}
}

func (s *Server) startTransfer(w http.ResponseWriter) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !s.transferBusy.CompareAndSwap(false, true) {
		fail(w, http.StatusConflict, "TransferBusy", "another transfer is in progress")
		return false
	}
	return true
}

func readTransfer(resp *http.Response, limit int64) ([]byte, error) {
	defer resp.Body.Close()
	if resp.ContentLength > limit {
		return nil, errTransferSize
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, errTransferSize
	}
	return data, err
}

func transferFailure(w http.ResponseWriter, err error) {
	// Never pass through URLs, credentials, upstream content or transport errors.
	if errors.Is(err, errTransferSize) {
		fail(w, 413, "TooLarge", "remote content exceeds size limit")
		return
	}
	fail(w, 502, "TransferFailed", "remote request failed or returned invalid data")
}
