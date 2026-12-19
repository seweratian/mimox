package compiler_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := compiler.DecodeJSON(data, into); err != nil {
		t.Fatal(err)
	}
}

// The goldens are the Dart compiler's output, but for one: a library that runs
// one own node alone also names that node as the exit.
func TestDartGoldens(t *testing.T) {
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
					Name       string
					ProfileID  int64 `json:"profileId,string"`
					Managed    compiler.ManagedSettings
					XrayPlugin *bool
					Scripts    []compiler.ScriptRecord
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
					snap, err := catalog.Load(ctx, filepath.Join(path, "catalog.db"), c.ProfileID)
					if err != nil {
						t.Fatal(err)
					}
					tape := compiler.NewReplay(c.Scripts)
					out, err := compiler.Compile(ctx, snap, compiler.Options{
						Managed:    &c.Managed,
						XrayPlugin: c.XrayPlugin,
						Script:     tape.Run,
					})
					if err != nil {
						t.Fatal(err)
					}
					if err := tape.Finish(); err != nil {
						t.Fatal(err)
					}
					data, err := json.Marshal(out)
					if err != nil {
						t.Fatal(err)
					}
					var got map[string]any
					if err := compiler.DecodeJSON(data, &got); err != nil {
						t.Fatal(err)
					}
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
