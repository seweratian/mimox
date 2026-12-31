//go:build linux && mimox_openwrt

package openwrt

import (
	"context"
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestProofRecord(t *testing.T) {
	r := tableReader{h: sha256.New()}
	msg := func(table string) []byte { return nftString([]byte{unix.NFPROTO_INET, 0, 1, 0}, 1, table) }
	start := string(r.h.Sum(nil))
	if !r.record(unix.NFT_MSG_GETTABLE, "", msg("other")) || string(r.h.Sum(nil)) != start {
		t.Fatal("foreign table influenced proof")
	}
	b := msg(TableName)
	if !r.record(unix.NFT_MSG_GETTABLE, "", b) || r.tables != 1 || string(r.h.Sum(nil)) == start {
		t.Fatal("missing table")
	}
	for _, bad := range [][]byte{nil, b[:len(b)-1], nftString(b, 1, TableName), append(msg(TableName), 0, 0, 0, 0)} {
		if r.record(unix.NFT_MSG_GETTABLE, "", bad) {
			t.Fatal("malformed record accepted")
		}
	}
	set := nftString(msg(TableName), 2, "lan_v4")
	if !r.record(unix.NFT_MSG_GETSET, "", set) || len(r.sets) != 1 || r.sets[0] != "lan_v4" {
		t.Fatal("missing set")
	}
	if r.record(unix.NFT_MSG_GETSETELEM, "lan_v6", set) {
		t.Fatal("wrong element set")
	}
}

type proofWatch struct{ pending, closed bool }

func (p *proofWatch) quiet() bool { return !p.pending }
func (p *proofWatch) close()      { p.closed = true }

func TestProofRecheck(t *testing.T) {
	g, w, read := readGeneration, watchNFT, readNFTProof
	defer func() { readGeneration, watchNFT, readNFTProof = g, w, read }()
	for _, tc := range []struct {
		name, proof         string
		race, event, accept bool
	}{
		{"unchanged", "a", false, false, true},
		{"changed", "b", false, false, false},
		{"timeout", "", false, false, false},
		{"concurrent generation", "a", true, false, false},
		{"pending event", "a", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			watcher := &proofWatch{pending: tc.event}
			watchNFT = func() policyEvents { return watcher }
			gen := uint32(11)
			readGeneration = func() (uint32, bool) { return gen, true }
			readNFTProof = func(context.Context) string {
				if tc.race {
					gen++
				}
				return tc.proof
			}
			s := tableSnapshot{generation: 10, checked: time.Now(), proof: "a", state: tableState{present: true, comment: "owned"}}
			defer s.invalidate()
			a := Adapter{snapshot: &s, runner: ExecRunner{}, nft: filepath.Join(t.TempDir(), "unavailable")}
			state, err := a.inspect(t.Context())
			if tc.accept {
				if err != nil || state.comment != "owned" || s.generation != 11 || watcher.closed {
					t.Fatal("failed to reuse identical snapshot", err)
				}
			} else if err == nil || s.proof != "" || !watcher.closed {
				t.Fatal("stale observation accepted", err)
			}
		})
	}
}
