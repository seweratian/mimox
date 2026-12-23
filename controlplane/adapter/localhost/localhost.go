// Package localhost coordinates daemon ownership and private local HTTP.
package localhost

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const discoveryFile = "daemon.json"

// ErrOwned means another process already owns the data root.
var ErrOwned = errors.New("data directory already has a running daemon")

// DefaultDataDir is the current user's MimoX configuration directory.
func DefaultDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find user config directory: %w", err)
	}
	return filepath.Join(dir, "mimox"), nil
}

// Owner holds a process-level lock until all daemon resources are released.
type Owner struct {
	dir       string
	lock      *os.File
	listener  net.Listener
	published bool
}

type endpoint struct {
	Network string `json:"network"`
	Address string `json:"address"`
	Token   string `json:"token,omitempty"`
}

// Acquire opens a private data directory and holds its process lock.
func Acquire(dir string) (*Owner, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := ensurePrivateDirectory(dir); err != nil {
		return nil, err
	}
	lock, err := lockFile(filepath.Join(dir, "daemon.lock"))
	if err != nil {
		return nil, fmt.Errorf("lock data directory: %w", err)
	}
	return &Owner{dir: dir, lock: lock}, nil
}

// Dir returns the absolute path used by the daemon.
func (o *Owner) Dir() string { return o.dir }

// Listen opens a Unix socket or a loopback-only TCP listener and publishes
// the connection details. The token is required for all TCP requests.
func (o *Owner) Listen(spec string) (_ net.Listener, _ string, err error) {
	if o.lock == nil || o.listener != nil {
		return nil, "", errors.New("owner cannot open another listener")
	}
	if spec == "" {
		spec = defaultListen(o.dir)
	}
	e := endpoint{Network: "tcp", Address: strings.TrimPrefix(spec, "tcp://")}
	if address, isUnix := strings.CutPrefix(spec, "unix:"); isUnix {
		e.Network, e.Address = "unix", strings.TrimPrefix(address, "//")
	}
	var listener net.Listener
	switch e.Network {
	case "unix":
		if !filepath.IsAbs(e.Address) {
			return nil, "", errors.New("Unix socket path must be absolute")
		}
		listener, err = listenUnix(e.Address)
	case "tcp":
		if !isLoopback(e.Address) {
			return nil, "", errors.New("TCP listener must use a loopback IP address")
		}
		var key [32]byte
		if _, err := rand.Read(key[:]); err != nil {
			return nil, "", fmt.Errorf("generate daemon token: %w", err)
		}
		e.Token = hex.EncodeToString(key[:])
		listener, err = net.Listen("tcp", e.Address)
	}
	if err != nil {
		return nil, "", fmt.Errorf("open daemon listener: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, listener.Close())
		}
	}()
	e.Address = listener.Addr().String()
	body, err := json.Marshal(e)
	if err != nil {
		return nil, "", err
	}
	if err := WritePrivate(filepath.Join(o.dir, discoveryFile), body); err != nil {
		return nil, "", fmt.Errorf("publish daemon discovery: %w", err)
	}
	o.listener, o.published = listener, true
	return listener, e.Token, nil
}

// Close removes this daemon's discovery, closes the listener and releases
// its lock. It is safe to call again after a successful shutdown.
func (o *Owner) Close() error {
	var err error
	if o.listener != nil {
		if e := o.listener.Close(); e != nil && !errors.Is(e, net.ErrClosed) {
			err = errors.Join(err, e)
		}
		o.listener = nil
	}
	if o.published {
		if e := os.Remove(filepath.Join(o.dir, discoveryFile)); e != nil && !errors.Is(e, os.ErrNotExist) {
			err = errors.Join(err, e)
		}
		o.published = false
	}
	if o.lock != nil {
		err = errors.Join(err, o.lock.Close())
		o.lock = nil
	}
	return err
}

// Client speaks HTTP only to the discovered local daemon.
type Client struct {
	http    *http.Client
	baseURL string
	token   string

	// Header is sent with every request.
	Header http.Header
}

// Connect reads the daemon endpoint from the selected data root.
func Connect(dir string) (*Client, error) {
	if err := privateDirectory(dir); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, discoveryFile))
	if err != nil {
		return nil, fmt.Errorf("read daemon discovery: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, fmt.Errorf("read daemon discovery: %w", err)
	}
	e := endpoint{}
	if len(data) > 4096 || json.Unmarshal(data, &e) != nil {
		return nil, errors.New("invalid daemon discovery")
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{ResponseHeaderTimeout: 2 * time.Minute}
	host := e.Address
	switch e.Network {
	case "unix":
		if !filepath.IsAbs(e.Address) || e.Token != "" {
			return nil, errors.New("invalid Unix socket discovery")
		}
		host = "mimox.local"
	case "tcp":
		key, err := hex.DecodeString(e.Token)
		if !isLoopback(e.Address) || err != nil || len(key) != 32 {
			return nil, errors.New("invalid loopback address or token in discovery")
		}
	default:
		return nil, errors.New("invalid daemon discovery network")
	}
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, e.Network, e.Address)
	}
	client := &http.Client{Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{http: client, baseURL: "http://" + host, token: e.Token}, nil
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	return err == nil && net.ParseIP(host).IsLoopback()
}

// Do sends a single bounded-by-context JSON request. The caller closes Body.
func (c *Client) Do(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, fmt.Errorf("prepare daemon request: %w", err)
	}
	if c.Header != nil {
		req.Header = c.Header.Clone()
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request local daemon: %w", err)
	}
	return resp, nil
}

// Close closes idle connections to the daemon.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// WritePrivate writes a private file and publishes it by a same-volume
// replacement. The data is synced before publication.
func WritePrivate(path string, data []byte) (err error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return fmt.Errorf("generate temporary file name: %w", err)
	}
	name := filepath.Join(filepath.Dir(path), ".mimox-"+hex.EncodeToString(id[:]))
	file, err := createPrivate(name)
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer func() {
		if err != nil {
			if remove := os.Remove(name); remove != nil && !errors.Is(remove, os.ErrNotExist) {
				err = errors.Join(err, remove)
			}
		}
	}()
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write private file: %w", err)
	}
	if err := replaceFile(name, path); err != nil {
		return fmt.Errorf("publish private file: %w", err)
	}
	return syncDirectory(filepath.Dir(path))
}

// RemovePrivate removes a private file and syncs its containing directory.
func RemovePrivate(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}
