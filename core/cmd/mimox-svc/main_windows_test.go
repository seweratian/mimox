package main

import (
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
)

// fakeService stops after some queries, or never.
type fakeService struct {
	left    int
	refuses error
}

func (f *fakeService) Control(svc.Cmd) (svc.Status, error) {
	return svc.Status{State: svc.StopPending}, f.refuses
}

func (f *fakeService) Query() (svc.Status, error) {
	if f.left == 0 {
		return svc.Status{State: svc.Stopped}, nil
	}
	f.left--
	return svc.Status{State: svc.StopPending}, nil
}

func TestStopAndWait(t *testing.T) {
	stopWait = 250 * time.Millisecond
	refused := errors.New("not active")
	// Stopped already: Windows refuses the stop, and that is fine.
	for _, f := range []*fakeService{{}, {left: 1}, {refuses: refused}} {
		if err := stopAndWait(f); err != nil {
			t.Errorf("%+v: %v", f, err)
		}
	}
	if err := stopAndWait(&fakeService{left: 1000, refuses: refused}); !errors.Is(err, refused) {
		t.Fatalf("a running service counted as stopped: %v", err)
	}
}

func TestCheckOwner(t *testing.T) {
	const me, other = "S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1002"
	command := `"C:\Program Files\MimoX\mimox-svc.exe" service -user ` + me
	if checkOwner(command, me) != nil || checkOwner(command, other) == nil || checkOwner("old.exe", me) != nil {
		t.Fatal("owner")
	}
}
