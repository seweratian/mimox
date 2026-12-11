package session

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
)

// changes returns the channel the next published change closes. Take it
// before reading state: a change after that read then still wakes the caller.
func (c *Coordinator) changes() <-chan struct{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.changed
}

// Watch returns the retained events after the cursor, waiting until there is
// at least one. When ctx ends first it returns no events and ctx's error.
func (c *Coordinator) Watch(ctx context.Context, after Cursor) ([]Event, error) {
	for {
		c.mu.RLock()
		changed := c.changed
		if after.InstanceID != c.instance || after.EventSeq < 0 || after.EventSeq > c.seq ||
			(len(c.events) > 0 && after.EventSeq < c.events[0].EventSeq-1) {
			c.mu.RUnlock()
			return nil, reject("SnapshotRequired", "watch cursor is outside the retained event window")
		}
		out := []Event{}
		for _, e := range c.events {
			if e.EventSeq > after.EventSeq {
				out = append(out, cloneEvent(e))
			}
		}
		c.mu.RUnlock()
		if len(out) > 0 {
			return out, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}

// Settled waits until the receipt leaves Accepted. When ctx ends first it
// returns the receipt as last read together with ctx's error.
func (c *Coordinator) Settled(ctx context.Context, clientID, requestID string, epoch Counter) (Receipt, error) {
	for {
		changed := c.changes()
		receipt, err := c.Result(ctx, clientID, requestID, epoch)
		if err != nil || receipt.Status != Accepted {
			return receipt, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
	}
}

// StopAndSettle stops whatever session is running as clientID and waits for
// that stop to settle. A command already executing is waited out, not raced.
func (c *Coordinator) StopAndSettle(ctx context.Context, clientID string) error {
	requestID := rand.Text()
	for {
		changed := c.changes()
		snap, err := c.Inspect(ctx)
		if err != nil {
			return err
		}
		if snap.Status == Idle && snap.Operation == nil {
			return nil
		}
		receipt, err := c.Submit(ctx, Request{ClientID: clientID, RequestID: requestID, CatalogEpoch: snap.CatalogEpoch,
			ExpectedGeneration: snap.Generation, Command: "stop"})
		if err == nil {
			if receipt, err = c.Settled(ctx, clientID, requestID, receipt.CatalogEpoch); err != nil {
				return err
			}
			switch {
			case receipt.Status == Succeeded:
				return nil
			case receipt.Failure != nil:
				return fmt.Errorf("%s: %s", receipt.Failure.Code, receipt.Failure.Message)
			case receipt.RecoveryFailure != nil:
				return fmt.Errorf("%s: %s", receipt.RecoveryFailure.Code, receipt.RecoveryFailure.Message)
			}
			return errors.New("session stop did not succeed")
		}
		var proto *ProtocolError
		if !errors.As(err, &proto) {
			return err
		}
		switch proto.Code {
		case "StaleGeneration", "StaleEpoch":
			// The snapshot is already out of date: read it again.
		case "Busy":
			select {
			case <-changed:
			case <-ctx.Done():
				return ctx.Err()
			}
		default:
			return err
		}
	}
}
