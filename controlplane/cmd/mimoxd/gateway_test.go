package main

import (
	"flag"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/openwrt"
	"github.com/seweratian/mimox/controlplane/adapter/stockengine"
)

func captureFor(t *testing.T, args ...string) (any, error) {
	t.Helper()
	flags := flag.NewFlagSet("mimoxd", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	mode := flags.String("capture-mode", "auto", "")
	g := addGatewayFlags(flags)
	if err := flags.Parse(args); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	adapter, inbounds, err := newCapture(*mode, dir, flags, g)
	if err != nil {
		return nil, err
	}
	_, err = stockengine.New(dir, "", "", stockengine.Options{Gateway: inbounds})
	return adapter, err
}

func TestCaptureModeSelectsGatewayOnlyExplicitly(t *testing.T) {
	if _, err := captureFor(t, "--capture-mode=none", "--gateway-lan=192.168.1.0/24"); err == nil ||
		!strings.Contains(err.Error(), "--gateway-lan") {
		t.Fatalf("gateway flag accepted without gateway mode: %v", err)
	}
	if _, err := captureFor(t, "--capture-mode=bogus"); err == nil {
		t.Fatal("unknown capture mode accepted")
	}
	if _, err := captureFor(t, "--capture-mode=none"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{
		{"--gateway-lan=192.168.1.0/33"},
		{"--gateway-lan=192.168.1.0/24", "--gateway-redirect-port=22"},
		{"--gateway-lan=192.168.1.0/24", "--gateway-management-ports=ssh"},
		{},
	} {
		if _, err := captureFor(t, append([]string{"--capture-mode=" + gatewayMode}, bad...)...); err == nil {
			t.Errorf("gateway accepted %v", bad)
		}
	}

	capture, err := captureFor(t, "--capture-mode="+gatewayMode, "--gateway-lan=192.168.1.0/24, 10.0.0.0/8",
		"--gateway-router-self", "--gateway-dns-port=1053", "--gateway-management-ports=8443")
	if runtime.GOOS != "linux" {
		if err == nil || !strings.Contains(err.Error(), "Linux") {
			t.Fatalf("gateway mode off Linux: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	spec := capture.(*openwrt.Adapter).Spec()
	if !spec.RouterSelf || !spec.DNSRedirect || spec.RedirectPort != 7892 || spec.RoutingMark != 0x162 ||
		len(spec.LanSubnets) != 2 || spec.ManagementPorts[len(spec.ManagementPorts)-1] != 8443 {
		t.Fatalf("gateway spec = %+v", spec)
	}
}

func TestGatewayHelperAndMark(t *testing.T) {
	if _, err := captureFor(t, "--capture-mode=none", "--gateway-helper=/var/run/mimox/gateway.sock"); err == nil ||
		!strings.Contains(err.Error(), "--gateway-helper") {
		t.Fatalf("helper accepted without gateway mode: %v", err)
	}
	lan := openwrt.GatewaySpec{LanSubnets: []string{"192.168.1.0/24"}, IPv4: true, RedirectPort: 7892, RoutingMark: 0x162}
	if g := engineGateway(lan); g.RoutingMark != 0 || g.RedirPort != 7892 {
		t.Fatalf("LAN-only gateway engine = %+v, want no mark", g)
	}
	lan.RouterSelf = true
	if g := engineGateway(lan); g.RoutingMark != 0x162 {
		t.Fatalf("router-self gateway engine = %+v, want the mark", g)
	}
	if runtime.GOOS != "linux" {
		return
	}
	capture, err := captureFor(t, "--capture-mode="+gatewayMode, "--gateway-lan=192.168.1.0/24",
		"--gateway-helper=/var/run/mimox/gateway.sock")
	if err != nil {
		t.Fatal(err)
	}
	if client, ok := capture.(*openwrt.HelperClient); !ok || client.Spec().RedirectPort != 7892 {
		t.Fatalf("helper capture = %T", capture)
	}
}
