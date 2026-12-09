package winsvc

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
)

const receiptVersion = 1

// runRecord names one run of mimox-svc that MimoX started: the run ID it
// chose for it and the upstream port, never the account.
type runRecord struct {
	Mode         string `json:"mode,omitempty"`
	Target       string `json:"target,omitempty"`
	DeploymentID string `json:"deploymentId,omitempty"`
	RunID        string `json:"runId,omitempty"`
	CorePort     int    `json:"corePort,omitempty"`
}

// ownershipReceipt is the confirmed run, if any, plus the run a command in
// flight may create. Pending is written before that command is sent and
// cleared once the service confirmed it, so a crash, a lost answer or a
// failed final write leaves enough on disk to recognize either run.
type ownershipReceipt struct {
	Version int `json:"v"`
	runRecord
	Pending *runRecord `json:"pending,omitempty"`
}

// owns says whether resp reports the very run this receipt confirmed. A
// receipt from before run IDs (RunID empty) owns nothing.
func (r *ownershipReceipt) owns(resp Response) bool {
	return r != nil && r.RunID != "" && r.Mode == observedMode(resp) &&
		resp.RunID == r.RunID && resp.CorePort == r.CorePort
}

func newRunID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand does not fail on supported platforms
	return hex.EncodeToString(b[:])
}

// settleLocked resolves a pending run against a status from a v6 service:
// the pending run is promoted when the service runs it (its answer was
// lost or the final write failed) and dropped otherwise, keeping the
// confirmed run. A receipt left with no run is removed.
func (a *Adapter) settleLocked(r *ownershipReceipt, status Response) (*ownershipReceipt, error) {
	if r == nil || r.Pending == nil {
		return r, nil
	}
	next := ownershipReceipt{runRecord: r.runRecord}
	if p := *r.Pending; status.RunID == p.RunID && status.CorePort == p.CorePort && observedMode(status) == p.Mode {
		next.runRecord = p
	}
	if next.Mode == "" {
		return nil, a.removeReceipt()
	}
	return &next, a.saveReceipt(next)
}

func (a *Adapter) receiptPath() string {
	return filepath.Join(a.dataDir, "session", "privileged.json")
}

func (a *Adapter) loadReceipt() (*ownershipReceipt, error) {
	data, err := os.ReadFile(a.receiptPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r ownershipReceipt
	if err := json.Unmarshal(data, &r); err != nil || r.Version != receiptVersion ||
		(r.Mode == "") != (r.Target == "") || (r.Mode == "" && r.Pending == nil) ||
		(r.Pending != nil && (r.Pending.Mode == "" || r.Pending.RunID == "")) {
		return nil, errors.New("privileged capture receipt is invalid")
	}
	return &r, nil
}

func (a *Adapter) saveReceipt(r ownershipReceipt) error {
	r.Version = receiptVersion
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	path := a.receiptPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return localhost.WritePrivate(path, append(data, '\n'))
}

func (a *Adapter) removeReceipt() error {
	err := os.Remove(a.receiptPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
