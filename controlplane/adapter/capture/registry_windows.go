//go:build windows

package capture

import (
	"context"
	"encoding/binary"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const internetSettings = "Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings"

var (
	wininet               = windows.NewLazySystemDLL("wininet.dll")
	procInternetSetOption = wininet.NewProc("InternetSetOptionW")
	ntdll                 = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryValueKey   = ntdll.NewProc("NtQueryValueKey")
	procNtSetValueKey     = ntdll.NewProc("NtSetValueKey")
)

const (
	keyValuePartialInformation = 2
	partialHeader              = 12
	internetOptionRefresh      = 37
	internetOptionChanged      = 39
)

type RegistryStore struct {
	Path          string
	NotifyWinINet bool
}

func (s RegistryStore) Read(context.Context) (Snapshot, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, s.Path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return emptySnapshot(), nil
	}
	if err != nil {
		return nil, err
	}
	defer key.Close()
	out := emptySnapshot()
	for _, field := range Fields {
		value, err := queryRaw(key, field)
		if err != nil {
			return nil, err
		}
		out[field] = value
	}
	return out, nil
}

func queryRaw(key registry.Key, name string) (Value, error) {
	unicodeName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return Value{}, err
	}
	buffer := make([]byte, 256)
	for {
		var required uint32
		status, _, _ := procNtQueryValueKey.Call(uintptr(key), uintptr(unsafe.Pointer(unicodeName)), keyValuePartialInformation, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), uintptr(unsafe.Pointer(&required)))
		switch windows.NTStatus(status) {
		case windows.STATUS_SUCCESS:
			typ := binary.LittleEndian.Uint32(buffer[4:8])
			length := binary.LittleEndian.Uint32(buffer[8:12])
			if uint64(partialHeader)+uint64(length) > uint64(len(buffer)) {
				return Value{}, errors.New("registry value length is out of range")
			}
			return Value{Present: true, Type: typ, Data: append([]byte(nil), buffer[partialHeader:partialHeader+length]...)}, nil
		case windows.STATUS_OBJECT_NAME_NOT_FOUND:
			return Value{}, nil
		case windows.STATUS_BUFFER_OVERFLOW, windows.STATUS_BUFFER_TOO_SMALL:
			if int(required) <= len(buffer) {
				required = uint32(len(buffer) * 2)
			}
			buffer = make([]byte, required)
		default:
			return Value{}, windows.NTStatus(status)
		}
	}
}

func (s RegistryStore) Write(_ context.Context, name string, value Value) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, s.Path, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) && !value.Present {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	if !value.Present {
		err := key.DeleteValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	unicodeName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return err
	}
	var data *byte
	if len(value.Data) > 0 {
		data = &value.Data[0]
	}
	status, _, _ := procNtSetValueKey.Call(uintptr(key), uintptr(unsafe.Pointer(unicodeName)), 0, uintptr(value.Type), uintptr(unsafe.Pointer(data)), uintptr(len(value.Data)))
	if windows.NTStatus(status) != windows.STATUS_SUCCESS {
		return windows.NTStatus(status)
	}
	return nil
}

func (s RegistryStore) Notify(context.Context) {
	if !s.NotifyWinINet {
		return
	}
	procInternetSetOption.Call(0, internetOptionChanged, 0, 0)
	procInternetSetOption.Call(0, internetOptionRefresh, 0, 0)
}
