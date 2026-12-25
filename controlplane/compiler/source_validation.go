package compiler

import (
	"context"
	"errors"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// ValidateSource checks the candidate from a catalog write without executing
// overrides or enforcing deployment-only engine locks.
func ValidateSource(ctx context.Context, snapshot catalog.Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in := compose(snapshot, DefaultManagedSettings(), true)
	result := Result{NameByNodeID: map[int64]string{}, NodeIDByName: map[string]int64{}}
	gen := generation{out: &result}
	gen.generate(in)
	if len(gen.errors) > 0 {
		return errors.New(strings.Join(gen.errors, "\n"))
	}
	return nil
}
