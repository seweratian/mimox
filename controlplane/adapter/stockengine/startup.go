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

func portsFree(ctx context.Context, deploy session.Deployment, xray []socksEndpoint) (err error) {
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
	ports := []int{controller, deploy.MixedPort}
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
		if port != controller {
			packet, err := lc.ListenPacket(ctx, "udp4", address(port))
			if err != nil {
				return fmt.Errorf("deployment UDP listener %d is occupied: %w", port, err)
			}
			reservations.reservations = append(reservations.reservations, packet)
		}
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
			if err := portsFree(ctx, d, endpoints); err == nil {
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
