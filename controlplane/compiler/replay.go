package compiler

import (
	"context"
	"fmt"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// ScriptRecord stores one ordered script call and its frozen outcome.
type ScriptRecord struct {
	InputDigest string `json:"inputDigest"`
	ScriptOutcome
}

// Replay reuses recorded outcomes for a single compile. Each use requires a
// fresh Replay, even when the records are shared across callers.
type Replay struct {
	records []ScriptRecord
	next    int
	failure error
}

// NewReplay creates a fresh cursor for frozen script calls.
func NewReplay(records []ScriptRecord) *Replay { return &Replay{records: records} }

// Run implements ScriptRunner and checks that the exact input was recorded.
func (r *Replay) Run(ctx context.Context, js string, config catalog.Config, profileName string) (ScriptOutcome, error) {
	if err := ctx.Err(); err != nil {
		return ScriptOutcome{}, err
	}
	if r.failure != nil {
		return ScriptOutcome{}, r.failure
	}
	call := r.next + 1
	if r.next >= len(r.records) {
		r.failure = fmt.Errorf("script call #%d: no recorded call", call)
		return ScriptOutcome{}, r.failure
	}
	actual, err := digest(catalog.Config{"js": js, "config": config, "profile": profileName})
	if err != nil {
		r.failure = fmt.Errorf("script call #%d input: %w", call, err)
		return ScriptOutcome{}, r.failure
	}
	record := r.records[r.next]
	if actual != record.InputDigest {
		r.failure = fmt.Errorf("script call #%d: input differs from recording", call)
		return ScriptOutcome{}, r.failure
	}
	r.next++
	out := record.ScriptOutcome
	out.Config = asMap(cloneJSON(out.Config))
	out.Logs = append([]string{}, out.Logs...)
	return out, nil
}

// Finish reports divergent or unconsumed calls.
func (r *Replay) Finish() error {
	if r.failure != nil {
		return r.failure
	}
	if r.next != len(r.records) {
		return fmt.Errorf("replayed %d of %d recorded script calls", r.next, len(r.records))
	}
	return nil
}
