package stockengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	stopGrace = 2 * time.Second
	reapTime  = 5 * time.Second
)

type child struct {
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error
}

func startChild(cmd *exec.Cmd) (*child, error) {
	c := &child{cmd: cmd, done: make(chan struct{})}
	started := make(chan error, 1)
	go func() {
		// On Linux the death signal follows the thread that created the child.
		// Keep the creating thread alive until Wait has reaped the child.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(c.done)

		configureChild(cmd)
		if err := cmd.Start(); err != nil {
			started <- fmt.Errorf("start engine child: %w", err)
			return
		}
		release, err := attachChild(cmd.Process)
		if err != nil {
			killErr := forceStop(cmd.Process)
			waitErr := cmd.Wait()
			started <- errors.Join(fmt.Errorf("own engine child: %w", err), killErr, waitErr)
			return
		}
		started <- nil
		c.waitErr = errors.Join(cmd.Wait(), release())
	}()
	if err := <-started; err != nil {
		<-c.done
		return nil, err
	}
	return c, nil
}

func (c *child) running() bool {
	if c == nil {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *child) stop(ctx context.Context) error {
	if !c.running() {
		return nil
	}
	softErr := gracefulStop(c.cmd.Process)
	if softErr == nil {
		timer := time.NewTimer(stopGrace)
		defer timer.Stop()
		select {
		case <-c.done:
			return nil
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	killErr := forceStop(c.cmd.Process)
	// Even after the caller cancels, finish reaping our child. The remaining
	// deadline is independent of the cancelled request's context.
	timer := time.NewTimer(reapTime)
	defer timer.Stop()
	select {
	case <-c.done:
		return nil
	case <-timer.C:
		if errors.Is(killErr, os.ErrProcessDone) {
			killErr = nil
		}
		return errors.Join(errors.New("engine did not exit after termination"), softErr, killErr)
	}
}

// Only return known categories and numeric indexes. Engine diagnostics can
// contain complete proxy definitions, credentials and subscription URLs.
type checkOutput []byte

func (out *checkOutput) Write(p []byte) (int, error) {
	const limit = 8192
	n := len(p)
	if n >= limit {
		*out = append((*out)[:0], p[n-limit:]...)
	} else {
		if drop := len(*out) + n - limit; drop > 0 {
			*out = (*out)[drop:]
		}
		*out = append(*out, p...)
	}
	return n, nil
}

var configIndex = regexp.MustCompile(`(proxy|proxy group|proxy-group|rules?|proxies)\s*\[([0-9]{1,7})\]`)

func (out checkOutput) category() string {
	s := strings.ToLower(string(out))
	switch {
	case strings.Contains(s, "relay type was removed"), strings.Contains(s, "with relay type"):
		return "relay-unsupported"
	case strings.Contains(s, "parse rule provider"), strings.Contains(s, "rule-set"):
		return "rule-provider"
	case strings.Contains(s, "mmdb"), strings.Contains(s, "geosite"), strings.Contains(s, "geoip"):
		return "geodata"
	}
	if m := configIndex.FindStringSubmatch(s); m != nil {
		switch m[1] {
		case "proxy", "proxies":
			return "proxy[" + m[2] + "]"
		case "rule", "rules":
			return "rule[" + m[2] + "]"
		default:
			return "group[" + m[2] + "]"
		}
	}
	switch {
	case strings.Contains(s, "address already in use"), strings.Contains(s, "only one usage"):
		return "port-in-use"
	case strings.Contains(s, "proxy group"), strings.Contains(s, "proxy-group"):
		return "group"
	}
	return "rejected"
}

func check(ctx context.Context, engine, command, workDir string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.Command(command, args...)
	cmd.Dir = workDir
	cmd.Env = engineEnvironment()
	var output checkOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	c, err := startChild(cmd)
	if err != nil {
		return fmt.Errorf("%s configuration check: %w", engine, err)
	}
	select {
	case <-c.done:
		if c.waitErr != nil {
			return fmt.Errorf("%s configuration check: %s: %w", engine, output.category(), c.waitErr)
		}
		return nil
	case <-ctx.Done():
		return errors.Join(fmt.Errorf("%s configuration check: %w", engine, ctx.Err()), c.stop(ctx))
	}
}

// Stock mihomo accepts controller, configuration and post-start script
// overrides from CLASH_* variables. The daemon must use the same rendered
// artifact and bindings for preflight and activation.
func engineEnvironment() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		if strings.HasPrefix(name, "CLASH_") || strings.HasPrefix(name, "XRAY_CONFIG_") ||
			name == "XRAY_LOCATION_CONFIG" || name == "XRAY.LOCATION.CONFIG" ||
			name == "XRAY_LOCATION_CONFDIR" || name == "XRAY.LOCATION.CONFDIR" {
			continue
		}
		out = append(out, entry)
	}
	return out
}
