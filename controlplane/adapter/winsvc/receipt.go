package winsvc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
)

const receiptVersion = 1

type ownershipReceipt struct {
	Version      int    `json:"v"`
	Mode         string `json:"mode"`
	Target       string `json:"target"`
	DeploymentID string `json:"deploymentId"`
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
	if err := json.Unmarshal(data, &r); err != nil || r.Version != receiptVersion || r.Mode == "" || r.Target == "" {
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
