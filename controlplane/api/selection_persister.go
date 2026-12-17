package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
	"github.com/seweratian/mimox/controlplane/session"
)

// selectionPersister stores the Coordinator's selections in the catalog. It
// only runs catalog transactions: it never takes the API gate and never
// calls back into the Coordinator, so the lock order stays one way.
type selectionPersister struct{ store *catalog.Store }

// NewSelectionPersister is the SelectionPersister given to session.Open.
func NewSelectionPersister(store *catalog.Store) session.SelectionPersister {
	return selectionPersister{store}
}

func (selectionPersister) Member(dep session.Deployment, group, member string, sources []string) (json.RawMessage, bool, error) {
	m := runtimeMember(dep, group, member, sources)
	data, err := json.Marshal(m)
	return data, m.RuntimeProxy != nil, err
}

func (p selectionPersister) Write(ctx context.Context, profileID int64, group string, epoch session.Counter, member json.RawMessage, fixed bool) error {
	var sel *catalog.Selection
	if member != nil {
		var m catalog.Member
		if err := json.Unmarshal(member, &m); err != nil {
			return fmt.Errorf("%w: %w", session.ErrSelectionRejected, err)
		}
		sel = &catalog.Selection{Member: m, Fixed: fixed}
	}
	err := p.store.WriteSelection(ctx, profileID, group, int64(epoch), sel)
	switch {
	case errors.Is(err, catalog.ErrEpochMismatch):
		return session.ErrEpochMismatch
	case errors.Is(err, catalog.ErrInvalidEdit), errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: %w", session.ErrSelectionRejected, err)
	}
	return err
}

// runtimeMember names a running member by its stable catalog identity: a
// node, a group of the profile or a builtin; anything else is a proxy the
// engine loaded at run time, tied to a provider only when exactly one of
// the group's providers holds the name.
func runtimeMember(dep session.Deployment, group, member string, sources []string) catalog.Member {
	switch id := dep.Identity.NodeIDByName[member]; {
	case id > 0:
		return catalog.Member{Node: &id}
	case slices.Contains(dep.GroupOrder, member):
		return catalog.Member{Group: &member}
	case policy.Builtin(member):
		return catalog.Member{Builtin: &member}
	}
	ref := catalog.RuntimeProxyRef{Group: group, Name: member}
	if len(sources) == 1 {
		ref.ProviderKind, ref.Provider = "proxy", sources[0]
	}
	return catalog.Member{RuntimeProxy: &ref}
}
