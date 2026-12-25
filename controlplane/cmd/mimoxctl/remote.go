package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/seweratian/mimox/controlplane/api/wire"
)

type remoteStatus struct {
	Enabled    bool   `json:"enabled"`
	Listen     string `json:"listen"`
	CertSHA256 string `json:"certSha256"`
	TokenCount int    `json:"tokenCount"`
	Name       string `json:"name"`
}

// The remote commands manage remote control tokens through the local
// daemon; the remote listener itself never serves these routes.

func (c cli) remoteStatus(data []byte) error {
	var st remoteStatus
	if err := json.Unmarshal(data, &st); err != nil {
		return errors.New("daemon returned invalid JSON")
	}
	if !st.Enabled {
		_, err := fmt.Fprintf(c.out, "remote control: off\ntokens: %d\n", st.TokenCount)
		return err
	}
	_, err := fmt.Fprintf(c.out, "remote control: on\nlisten: %s\ncertificate sha256: %s\ntokens: %d\n", st.Listen, st.CertSHA256, st.TokenCount)
	return err
}

func (c cli) remoteTokens(data []byte) error {
	var list struct {
		Tokens []wire.RemoteToken `json:"tokens"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return errors.New("daemon returned invalid JSON")
	}
	for _, t := range list.Tokens {
		if _, err := fmt.Fprintf(c.out, "%s\t%s\t%s\t%s\n", t.ID, t.Role, t.CreatedAt, t.Name); err != nil {
			return err
		}
	}
	return nil
}

func (c cli) revokeToken(ctx context.Context, args []string) error {
	if !validTokenID(args[0]) {
		return errUsage
	}
	return c.show(ctx, http.MethodDelete, "/v1/remote/tokens/"+args[0], nil)
}

func (c cli) pair(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("remote pair", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	name := flags.String("name", "MimoX client", "")
	addr := flags.String("addr", "", "")
	jsonOut := flags.Bool("json", false, "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errUsage
	}
	if *role != "admin" && *role != "operator" && *role != "readonly" {
		return errUsage
	}
	if *addr != "" && !validAddr(*addr) {
		return fmt.Errorf("--addr %q must be HOST:PORT", *addr)
	}
	body, err := c.request(ctx, http.MethodPost, "/v1/remote/tokens", wire.RemoteTokenRequest{Name: *name, Role: *role}, maxResponse)
	if err != nil {
		return err
	}
	var issued wire.RemoteTokenResponse
	if err := json.Unmarshal(body, &issued); err != nil || issued.Token == "" || issued.CertSHA256 == "" {
		return errors.New("daemon returned an invalid token answer")
	}
	address := *addr
	if address == "" {
		host, _, err := net.SplitHostPort(issued.Listen)
		if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
			return fmt.Errorf("the daemon listens on %q; pass --addr with the router's LAN address", issued.Listen)
		}
		address = issued.Listen
	}
	query := url.Values{"addr": {address}, "fp": {issued.CertSHA256}, "token": {issued.Token}}
	if issued.DeviceName != "" {
		query.Set("name", issued.DeviceName)
	}
	link := "mimox://remote?" + query.Encode()
	if !*jsonOut {
		_, err := fmt.Fprintln(c.out, link)
		return err
	}
	out, err := json.Marshal(struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Role       string `json:"role"`
		Addr       string `json:"addr"`
		CertSHA256 string `json:"certSha256"`
		Link       string `json:"link"`
	}{issued.ID, issued.Name, issued.Role, address, issued.CertSHA256, link})
	if err != nil {
		return err
	}
	return c.print(out)
}

func validTokenID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

func validAddr(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || strings.IndexFunc(host, unicode.IsControl) >= 0 || strings.ContainsAny(host, "/?#@ ") {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n < 65536
}
