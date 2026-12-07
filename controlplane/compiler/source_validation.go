package compiler

import (
	"context"
	"errors"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

// ValidateSource checks the candidate from a catalog write without executing
// overrides or enforcing deployment-only engine locks and plugin availability.
func ValidateSource(ctx context.Context, snapshot catalog.Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in := compose(snapshot, DefaultManagedSettings(), policy.EngineOptions{IgnoreChoice: true})
	result := Result{NameByNodeID: map[int64]string{}, NodeIDByName: map[string]int64{}}
	gen := generation{out: &result}
	gen.generate(in, nil)
	if len(gen.errors) > 0 {
		return errors.New(strings.Join(gen.errors, "\n"))
	}
	return nil
}
