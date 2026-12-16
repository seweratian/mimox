package shared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// SOCKSEndpoint is a private authenticated loopback SOCKS5 inbound.
type SOCKSEndpoint struct {
	Port           int
	User, Password string
}

type xrayConfig struct {
	Inbounds []struct {
		Port     int    `json:"port"`
		Listen   string `json:"listen"`
		Protocol string `json:"protocol"`
		Settings struct {
			Auth     string `json:"auth"`
			Accounts []struct {
				User string `json:"user"`
				Pass string `json:"pass"`
			} `json:"accounts"`
		} `json:"settings"`
	} `json:"inbounds"`
}

func ReadSOCKSEndpoints(data []byte) ([]SOCKSEndpoint, error) {
	var xray xrayConfig
	if err := json.Unmarshal(data, &xray); err != nil {
		return nil, fmt.Errorf("read generated Xray configuration: %w", err)
	}
	if len(xray.Inbounds) == 0 {
		return nil, errors.New("Xray configuration has no SOCKS inbounds")
	}
	endpoints := make([]SOCKSEndpoint, 0, len(xray.Inbounds))
	seen := make(map[int]bool, len(xray.Inbounds))
	for _, in := range xray.Inbounds {
		if in.Listen != Loopback || in.Port < 1 || in.Port > 65535 || seen[in.Port] ||
			in.Protocol != "socks" || in.Settings.Auth != "password" || len(in.Settings.Accounts) != 1 {
			return nil, errors.New("Xray inbound must be a distinct private authenticated SOCKS endpoint")
		}
		u := in.Settings.Accounts[0]
		if len(u.User) == 0 || len(u.User) > 255 || len(u.Pass) == 0 || len(u.Pass) > 255 {
			return nil, errors.New("Xray generated an invalid SOCKS account")
		}
		endpoints = append(endpoints, SOCKSEndpoint{Port: in.Port, User: u.User, Password: u.Pass})
		seen[in.Port] = true
	}
	return endpoints, nil
}

func ProbeSOCKS(ctx context.Context, endpoint SOCKSEndpoint) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", Address(endpoint.Port))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{5, 1, 2}); err != nil {
		return err
	}
	var response [2]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		return err
	}
	if response != [2]byte{5, 2} {
		return errors.New("Xray SOCKS endpoint did not offer password authentication")
	}
	auth := []byte{1, byte(len(endpoint.User))}
	auth = append(auth, endpoint.User...)
	auth = append(auth, byte(len(endpoint.Password)))
	auth = append(auth, endpoint.Password...)
	if _, err := conn.Write(auth); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		return err
	}
	if response != [2]byte{1, 0} {
		return errors.New("Xray SOCKS endpoint rejected this deployment's account")
	}
	return nil
}
