package stockengine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/seweratian/mimox/controlplane/session"
)

// StreamLogs opens one cancelable NDJSON stream, independent of lifecycle RPCs.
func (c Controller) StreamLogs(ctx context.Context, emit func(string, string)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/logs?level=info", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	client := *c.client
	client.Timeout = 0 // The log subscriber owns the deadline, including quiet periods.
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("log stream rejected")
	}
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() {
		var line struct{ Type, Payload string }
		if json.Unmarshal(scanner.Bytes(), &line) != nil {
			return errors.New("invalid log event")
		}
		switch line.Type {
		case "info", "warning", "error", "debug":
			if c.secret != "" {
				line.Payload = strings.ReplaceAll(line.Payload, c.secret, "***")
			}
			if addr := strings.TrimPrefix(c.base, "http://"); addr != "" && addr != "mihomo" {
				line.Payload = strings.ReplaceAll(line.Payload, addr, "***")
			}
			emit(line.Type, line.Payload)
		}
	}
	return scanner.Err()
}

func (a *Adapter) StreamLogs(ctx context.Context, id string, emit func(string, string)) error {
	r, err := a.runtimeRun(id)
	if err != nil {
		return err
	}
	err = tcpController(r.deploy).StreamLogs(ctx, emit)
	if a.active() != r || !r.primary.running() {
		return session.ErrDeploymentChanged
	}
	return err
}
