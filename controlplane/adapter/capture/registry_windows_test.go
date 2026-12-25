//go:build windows

package capture

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func temporaryRegistryStore(t *testing.T) RegistryStore {
	t.Helper()
	path := fmt.Sprintf("Software\\MimoXTest\\capture-%d-%d", os.Getpid(), time.Now().UnixNano())
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	if err := key.Close(); err != nil {
		t.Fatal(err)
	}
	store := RegistryStore{Path: path, NotifyWinINet: false}
	t.Cleanup(func() {
		for _, field := range Fields {
			_ = store.Write(t.Context(), field, Value{})
		}
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil && err != registry.ErrNotExist {
			t.Errorf("delete temporary registry key: %v", err)
		}
		// Remove the shared parent too once no other test key remains.
		_ = registry.DeleteKey(registry.CURRENT_USER, `Software\MimoXTest`)
	})
	return store
}

func TestWindowsRegistryRawValuesRoundTripWithoutNormalization(t *testing.T) {
	store := temporaryRegistryStore(t)
	if store.NotifyWinINet || !strings.HasPrefix(store.Path, "Software\\MimoXTest\\") || store.Path == internetSettings {
		t.Fatal("test registry store is not isolated under HKCU\\Software\\MimoXTest")
	}
	want := Snapshot{
		"ProxyEnable":   {Present: true, Type: TypeSZ, Data: []byte{0x31, 0x00}},
		"ProxyServer":   {Present: true, Type: TypeExpandSZ, Data: []byte{0x68, 0x00, 0x74, 0x00, 0x74, 0x00, 0x70, 0x00}},
		"ProxyOverride": {Present: true, Type: 3, Data: []byte{0x00, 0xff, 0x10, 0x80, 0x7f}},
		"AutoConfigURL": {Present: true, Type: TypeSZ, Data: []byte{0x70, 0x00, 0x61, 0x00, 0x63, 0x00}},
	}
	for _, field := range Fields {
		if err := store.Write(t.Context(), field, want[field]); err != nil {
			t.Fatalf("write %s: %v", field, err)
		}
	}
	got, err := store.Read(t.Context())
	if err != nil || !WindowsSchema.snapshotsEqual(got, want) {
		t.Fatalf("registry values were normalized: got=%+v want=%+v err=%v", got, want, err)
	}
	if err := store.Write(t.Context(), "ProxyOverride", Value{}); err != nil {
		t.Fatal(err)
	}
	got, err = store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got["ProxyOverride"].Present {
		t.Fatal("deleted value is still present")
	}
	if !got["ProxyServer"].Equal(want["ProxyServer"]) || !got["AutoConfigURL"].Equal(want["AutoConfigURL"]) {
		t.Fatal("deleting one value changed other raw values")
	}
}

func TestWindowsRegistryReadOfMissingTemporaryKeyIsEmpty(t *testing.T) {
	path := fmt.Sprintf("Software\\MimoXTest\\missing-%d-%d", os.Getpid(), time.Now().UnixNano())
	store := RegistryStore{Path: path, NotifyWinINet: false}
	got, err := store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(WindowsSchema.differing(got, emptySnapshot())) != 0 {
		t.Fatalf("missing key = %+v", got)
	}
}
