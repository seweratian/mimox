package compiler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := DecodeJSON(data, into); err != nil {
		t.Fatal(err)
	}
}

// The goldens are the Dart compiler's output, but for the exits: a library
// that runs one own node alone names that node, and GLOBAL leads to the
// primary group until the user chooses.
func TestRecordedCompiles(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "v3a")
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, dir := range dirs {
		if !dir.IsDir() || dir.Name() == "data02" {
			continue
		}
		count++
		path := filepath.Join(root, dir.Name())
		t.Run(dir.Name(), func(t *testing.T) {
			var args struct {
				Cases []struct {
					Name      string
					ProfileID int64 `json:"profileId,string"`
					Managed   ManagedSettings
					Scripts   []scriptRecord
				}
			}
			var expected struct{ Cases []map[string]any }
			readJSON(t, filepath.Join(path, "input.json"), &args)
			readJSON(t, filepath.Join(path, "expected.json"), &expected)
			if len(args.Cases) == 0 || len(args.Cases) != len(expected.Cases) {
				t.Fatal("invalid case count")
			}
			for idx, c := range args.Cases {
				t.Run(c.Name, func(t *testing.T) {
					ctx := context.Background()
					snap := goldenSnapshot(t, filepath.Join(path, "catalog.db"), c.ProfileID)
					if err := errors.Join(catalog.NormalizeNumbers(c.Managed.Advanced), catalog.NormalizeNumbers(c.Managed.DNS)); err != nil {
						t.Fatal(err)
					}
					tape := replay{records: c.Scripts}
					out, err := Compile(ctx, snap, Options{Managed: &c.Managed, Script: tape.run})
					if err != nil {
						t.Fatal(err)
					}
					if tape.next != len(c.Scripts) {
						t.Fatalf("ran %d of %d recorded scripts", tape.next, len(c.Scripts))
					}
					got := goldenResult(t, out)
					got["name"] = c.Name
					want := expected.Cases[idx]
					for field, value := range want {
						if !reflect.DeepEqual(got[field], value) {
							actual, _ := json.Marshal(got[field])
							expected, _ := json.Marshal(value)
							t.Errorf("%s\n got %s\nwant %s", field, actual, expected)
						}
					}
					for field := range got {
						if _, ok := want[field]; !ok {
							t.Errorf("unexpected field %s", field)
						}
					}
				})
			}
		})
	}
	if count != 5 {
		t.Fatalf("expected five fixture directories, got %d", count)
	}
}

// goldenSnapshot reads a frozen catalog as an upgraded install does: from a
// copy the store has opened.
func goldenSnapshot(t *testing.T, path string, profileID int64) catalog.Snapshot {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copied := filepath.Join(dir, "catalog.db")
	if err := os.WriteFile(copied, data, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.OpenStore(t.Context(), copied, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	snap, err := store.Snapshot(t.Context(), profileID)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// goldenResult is out in the shape of the recorded results: each group's
// member name, with fixed choices listed again.
func goldenResult(t *testing.T, out Result) map[string]any {
	t.Helper()
	selections, fixed := map[string]string{}, map[string]string{}
	for group, intent := range out.Selections {
		selections[group] = intent.Member
		if intent.Fixed {
			fixed[group] = intent.Member
		}
	}
	issues := []map[string]any{}
	for _, e := range out.EngineIssues {
		issues = append(issues, map[string]any{"backend": e.Backend, "code": e.Code, "nodeId": strconv.FormatInt(e.NodeID, 10), "field": e.Field})
	}
	data, err := json.Marshal(map[string]any{
		"planId": out.PlanID, "plan": out.Plan, "bindings": out.Bindings, "unbound": out.Unbound, "config": out.Config,
		"layer": out.Layer, "error": out.Error, "nodes": out.Nodes, "groups": out.Groups, "rules": out.Rules,
		"selections": selections, "fixedSelections": fixed, "warnings": out.Warnings, "engineIssues": issues,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := DecodeJSON(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// scriptRecord is one recorded script call: what it was given and returned.
type scriptRecord struct {
	InputDigest string
	Config      catalog.Config
}

// replay answers script calls from their records, in order.
type replay struct {
	records []scriptRecord
	next    int
}

func (r *replay) run(_ context.Context, js string, config catalog.Config, profileName string) (ScriptOutcome, error) {
	if r.next == len(r.records) {
		return ScriptOutcome{}, errors.New("no recorded call")
	}
	input, err := digest(catalog.Config{"js": js, "config": config, "profile": profileName})
	if err != nil {
		return ScriptOutcome{}, err
	}
	record := r.records[r.next]
	if input != record.InputDigest {
		return ScriptOutcome{}, errors.New("the input differs from the recording")
	}
	r.next++
	return ScriptOutcome{Config: record.Config}, nil
}
