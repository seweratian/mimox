package session

import (
	"context"
	"crypto/rand"
	"errors"
	"time"
)

// Run submits r and waits until the command has ended or ctx has.
func (c *Coordinator) Run(ctx context.Context, r Request) (Receipt, error) {
	receipt, err := c.Submit(ctx, r)
	if err != nil || receipt.Status != Accepted {
		return receipt, err
	}
	if err := c.enter(ctx); err != nil {
		return receipt, err
	}
	var done chan struct{}
	for _, op := range []*operation{c.running, c.stopNext} {
		if op != nil && op.request.ClientID == r.ClientID && op.request.RequestID == r.RequestID {
			done = op.done
		}
	}
	c.leave()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return receipt, ctx.Err()
		}
	}
	return c.Result(ctx, r.ClientID, r.RequestID, r.CatalogEpoch)
}

// Stop brings the session to idle on behalf of client, whatever else is
// going on: it waits out another stop and follows a changed session. An
// idle session is left alone.
func (c *Coordinator) Stop(ctx context.Context, client string) error {
	for {
		snapshot, err := c.Inspect(ctx)
		if err != nil {
			return err
		}
		if snapshot.Status == Idle && snapshot.Operation == nil {
			return nil
		}
		receipt, err := c.Run(ctx, Request{ClientID: client, RequestID: rand.Text(), CatalogEpoch: snapshot.CatalogEpoch,
			ExpectedGeneration: snapshot.Generation, Command: "stop"})
		var refused *ProtocolError
		switch {
		case errors.As(err, &refused) && (refused.Code == "Busy" || refused.Code == "StaleGeneration" || refused.Code == "StaleEpoch"):
		case err != nil:
			return err
		case receipt.Status == Succeeded:
			return nil
		case receipt.Failure != nil:
			return receipt.Failure
		default:
			return errors.New("session stop did not succeed")
		}
		select {
		case <-time.After(25 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
