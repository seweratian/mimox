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

// selectionPersister stores the Coordinator's confirmed runtime selections.
// It only runs catalog transactions: it never takes the API gate and never
// calls back into the Coordinator, so the lock order stays one way.
type selectionPersister struct{ store *catalog.Store }

// NewSelectionPersister is the SelectionPersister given to session.Open.
func NewSelectionPersister(store *catalog.Store) session.SelectionPersister {
	return selectionPersister{store}
}

func (p selectionPersister) PrepareSelect(ctx context.Context, dep session.Deployment, group, member string) (session.SelectionSnapshot, error) {
	raw, err := json.Marshal(runtimeMember(dep, group, member))
	if err != nil {
		return session.SelectionSnapshot{}, fmt.Errorf("%w: %v", session.ErrSelectionRejected, err)
	}
	snap, err := p.PrepareUnpin(ctx, dep, group)
	snap.MemberJSON = raw
	return snap, err
}

func (p selectionPersister) PrepareUnpin(ctx context.Context, dep session.Deployment, group string) (session.SelectionSnapshot, error) {
	base, err := p.store.SelectionBase(ctx, dep.ProfileID, group)
	return session.SelectionSnapshot{CatalogEpoch: session.Counter(base.Epoch), CatalogRevision: base.Revision, BaseSelectionVersion: base.Version}, err
}

func (p selectionPersister) PersistSelection(ctx context.Context, dep session.Deployment, group string, snap session.SelectionSnapshot, intent session.SelectionIntent) (int64, error) {
	w, err := selectionWrite(dep.ProfileID, group, snap.CatalogEpoch, snap.CatalogRevision, snap.BaseSelectionVersion, snap.MemberJSON, intent.Fixed)
	if err != nil {
		return 0, err
	}
	version, err := p.store.WriteSelection(ctx, w)
	return version, sessionError(err)
}

func (p selectionPersister) DeleteSelection(ctx context.Context, dep session.Deployment, group string, snap session.SelectionSnapshot) (int64, error) {
	version, err := p.store.WriteSelection(ctx, selectionDelete(dep.ProfileID, group, snap.CatalogEpoch, snap.CatalogRevision, snap.BaseSelectionVersion))
	return version, sessionError(err)
}

var pendingStatus = map[catalog.PendingResult]session.PendingApplyStatus{
	catalog.PendingApplied: session.PendingApplied, catalog.PendingAlreadyApplied: session.PendingAlreadyApplied,
	catalog.PendingSuperseded: session.PendingSuperseded, catalog.PendingObsolete: session.PendingObsolete,
	catalog.PendingUnresolved: session.PendingUnresolved,
}

func (p selectionPersister) ApplyPending(ctx context.Context, e session.PendingSelectionEntry) (session.PendingApplyStatus, error) {
	w := selectionDelete(e.ProfileID, e.Group, e.CatalogEpoch, e.CatalogRevision, e.BaseSelectionVersion)
	if !e.Delete {
		var err error
		if w, err = selectionWrite(e.ProfileID, e.Group, e.CatalogEpoch, e.CatalogRevision, e.BaseSelectionVersion, e.MemberJSON, e.Intent.Fixed); err != nil {
			return session.PendingObsolete, nil // no member it could store: never a delete
		}
	}
	result, err := p.store.ApplyPendingSelection(ctx, w)
	if errors.Is(err, catalog.ErrInvalidEdit) {
		return session.PendingObsolete, nil
	}
	return pendingStatus[result], err
}

// selectionDelete is the catalog write that clears group under a snapshot.
func selectionDelete(profileID int64, group string, epoch session.Counter, revision string, version int64) catalog.SelectionWrite {
	return catalog.SelectionWrite{ProfileID: profileID, Group: group, Base: catalog.SelectionBase{Epoch: int64(epoch), Revision: revision, Version: version}}
}

// selectionWrite rebuilds the catalog write of a choice from a snapshot.
// The member JSON is required: only selectionDelete clears a choice.
func selectionWrite(profileID int64, group string, epoch session.Counter, revision string, version int64, member json.RawMessage, fixed bool) (catalog.SelectionWrite, error) {
	w := selectionDelete(profileID, group, epoch, revision, version)
	var m catalog.Member
	if err := json.Unmarshal(member, &m); err != nil {
		return w, fmt.Errorf("%w: %v", session.ErrSelectionRejected, err)
	}
	w.Selection = &catalog.Selection{Member: m, Fixed: fixed}
	return w, nil
}

// runtimeMember names a running member by its stable catalog identity: a
// node, a group of the profile or a builtin; anything else is a proxy the
// engine loaded at run time, tied to the group's provider when it has one.
func runtimeMember(dep session.Deployment, group, member string) catalog.Member {
	switch id := dep.Identity.NodeIDByName[member]; {
	case id > 0:
		return catalog.Member{Node: &id}
	case slices.Contains(dep.GroupOrder, member):
		return catalog.Member{Group: &member}
	case policy.Builtin(member):
		return catalog.Member{Builtin: &member}
	}
	ref := catalog.RuntimeProxyRef{Group: group, Name: member}
	if providers := dep.Identity.GroupProviders[group]; len(providers) == 1 {
		ref.ProviderKind, ref.Provider = "proxy", providers[0]
	}
	return catalog.Member{RuntimeProxy: &ref}
}

// sessionError maps catalog refusals onto the errors the Coordinator acts on.
func sessionError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, catalog.ErrSelectionSuperseded):
		return session.ErrSelectionSuperseded
	case errors.Is(err, catalog.ErrEpochMismatch):
		return session.ErrEpochMismatch
	case errors.Is(err, catalog.ErrStructureMismatch):
		return session.ErrCatalogRevisionMismatch
	case errors.Is(err, catalog.ErrInvalidEdit), errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: %v", session.ErrSelectionRejected, err)
	}
	return err
}
