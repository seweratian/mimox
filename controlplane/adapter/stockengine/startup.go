package stockengine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

// CheckLAN checks the requested interface after the old deployment stops.
// Startup cleanup must not require an old DHCP address to still exist.
func CheckLAN(ctx context.Context, d session.Deployment) error {
	if d.LANAddress == "" {
		return nil
	}
	for _, port := range proxyPorts(d) {
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", net.JoinHostPort(d.LANAddress, strconv.Itoa(port)))
		if err != nil {
			return fmt.Errorf("LAN TCP listener %d unavailable: %w", port, err)
		}
		if err := listener.Close(); err != nil {
			return err
		}
	}
	return nil
}

// portsFree proves a deployment's loopback listeners, and the fixed gateway
// inbound when one is configured, can be bound again.
func portsFree(ctx context.Context, deploy session.Deployment, xray []socksEndpoint, gateway int) (err error) {
	_, raw, err := net.SplitHostPort(deploy.ControllerAddr)
	if err != nil {
		return err
	}
	controller, err := strconv.Atoi(raw)
	if err != nil {
		return err
	}
	var reservations rendered
	defer func() { err = errors.Join(err, reservations.close()) }()
	ports := append(proxyPorts(deploy), controller)
	if deploy.PrivilegedSocksPort != 0 {
		ports = append(ports, deploy.PrivilegedSocksPort)
	}
	for _, endpoint := range xray {
		ports = append(ports, endpoint.port)
	}
	for _, port := range ports {
		if port < 1 || port > 65535 {
			return errors.New("invalid captured listener port")
		}
		lc := &net.ListenConfig{}
		listener, err := lc.Listen(ctx, "tcp4", address(port))
		if err != nil {
			return fmt.Errorf("deployment TCP listener %d is occupied: %w", port, err)
		}
		reservations.reservations = append(reservations.reservations, listener)
		if port != controller && port != deploy.HTTPPort {
			packet, err := lc.ListenPacket(ctx, "udp4", address(port))
			if err != nil {
				return fmt.Errorf("deployment UDP listener %d is occupied: %w", port, err)
			}
			reservations.reservations = append(reservations.reservations, packet)
		}
	}
	if gateway != 0 {
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", fmt.Sprintf(":%d", gateway))
		if err != nil {
			return fmt.Errorf("gateway TCP listener %d is occupied: %w", gateway, err)
		}
		reservations.reservations = append(reservations.reservations, listener)
	}
	return nil
}

// CleanupStartup confirms that recorded listeners from a previous service
// instance have gone away. It never terminates an unidentified PID or listener.
func (a *Adapter) CleanupStartup(parent context.Context, suspects []session.Deployment) error {
	a.life.Lock()
	defer a.life.Unlock()
	if err := stopRun(parent, a.active()); err != nil {
		return err
	}
	a.publish(nil)
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for _, d := range suspects {
		endpoints, err := a.endpoints(d)
		if err != nil {
			// Without the exact replayable artifact the previous instance's
			// listener ownership cannot be determined.
			return fmt.Errorf("inspect previous deployment: %w", err)
		}
		for {
			if err := portsFree(ctx, d, endpoints, a.gatewayPort()); err == nil {
				break
			} else if ctx.Err() != nil {
				return errors.Join(errors.New("previous deployment listeners are still occupied"), err, ctx.Err())
			}
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
	}
	return nil
}
