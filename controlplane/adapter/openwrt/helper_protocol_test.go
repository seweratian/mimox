package openwrt

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// P3-02: one helper message is one JSON value and nothing after it.
func TestHelperMessageRefusesTrailingData(t *testing.T) {
	const msg = `{"v":1,"op":"observe"}`
	for _, line := range []string{msg + ` {"extra":1}`, msg + ` 123`, msg + ` junk`, msg + `}`, msg + `]`, msg + `{}`} {
		var req helperRequest
		if err := readMessage(strings.NewReader(line+"\n"), &req); err == nil || !strings.Contains(err.Error(), "trailing data") {
			t.Errorf("%q = %v, want trailing data refused", line, err)
		}
	}
	var req helperRequest
	if err := readMessage(strings.NewReader(msg+" \t\r\n"), &req); err != nil || req.Version != 1 || req.Op != "observe" {
		t.Fatalf("trailing whitespace: %+v, %v", req, err)
	}
}

// chunkWriter takes at most n bytes a call, as a busy socket may.
type chunkWriter struct {
	bytes.Buffer
	n int
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	if w.n == 0 {
		return 0, nil
	}
	return w.Buffer.Write(p[:min(len(p), w.n)])
}

func TestHelperMessageWritesEveryByte(t *testing.T) {
	w := &chunkWriter{n: 3}
	sent := helperRequest{Version: 1, Op: "apply", Action: "keepCurrent"}
	if err := writeMessage(w, sent); err != nil {
		t.Fatal(err)
	}
	var got helperRequest
	if err := readMessage(&w.Buffer, &got); err != nil || !reflect.DeepEqual(got, sent) {
		t.Fatalf("read back %+v, %v; want %+v", got, err, sent)
	}
	if err := writeMessage(&chunkWriter{}, sent); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("writer that takes nothing = %v, want io.ErrShortWrite", err)
	}
}
