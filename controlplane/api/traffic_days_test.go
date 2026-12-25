package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

func totals(deployment string, up, down session.Counter) session.ConnectionsSnapshot {
	return session.ConnectionsSnapshot{DeploymentID: deployment, UploadTotal: up, DownloadTotal: down}
}

func TestTrafficLogCountsByDayAndDeployment(t *testing.T) {
	var l trafficLog
	day := time.Date(2026, 12, 24, 23, 59, 0, 0, time.Local)
	l.add(day, totals("a", 10, 100))
	l.add(day, totals("a", 15, 150))
	l.add(day.Add(2*time.Minute), totals("a", 16, 170))
	// The next deployment starts from zero, even when it is past the last
	// total by the time it is read.
	l.add(day.Add(3*time.Minute), totals("b", 20, 200))
	want := []dayTraffic{{"2026-12-24", 15, 150}, {"2026-12-25", 21, 220}}
	if len(l.days) != 2 || l.days[0] != want[0] || l.days[1] != want[1] {
		t.Fatalf("days = %+v, want %+v", l.days, want)
	}

	// A clock that was ahead leaves its day; counting goes on in order.
	l.add(day.AddDate(4, 0, 0), totals("b", 21, 200))
	l.add(day.Add(4*time.Minute), totals("b", 22, 200))
	if len(l.days) != 3 || l.days[1].Upload != 22 || l.days[2] != (dayTraffic{"2030-12-24", 1, 0}) {
		t.Fatalf("days after a wrong clock = %+v", l.days)
	}
	for i := range 2 * trafficDaysKept {
		l.add(day.AddDate(0, 0, i), totals("b", session.Counter(100+i), 200))
	}
	if len(l.days) != trafficDaysKept {
		t.Fatalf("%d days kept, want %d", len(l.days), trafficDaysKept)
	}
}

func TestTrafficLogSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.json")
	var l trafficLog
	l.add(time.Now(), totals("a", 1, 2))
	if err := l.save(path); err != nil {
		t.Fatal(err)
	}
	var next trafficLog
	if err := next.load(path); err != nil || len(next.days) != 1 || next.days[0] != l.days[0] {
		t.Fatalf("loaded %+v, %v; want %+v", next.days, err, l.days)
	}
	if err := os.WriteFile(path, []byte(`[{"day":1}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := next.load(path); err == nil || next.days != nil {
		t.Fatalf("a damaged file: %+v, %v", next.days, err)
	}
}

// A phone may end the process soon after a session and a daemon at any
// time, so neither waits for the next regular save.
func TestCountTrafficSavesAfterASessionAndAtTheEnd(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	path := filepath.Join(t.TempDir(), "traffic.json")
	saved := func() session.Counter {
		var l trafficLog
		if err := l.load(path); err != nil || len(l.days) != 1 {
			t.Fatalf("saved %+v, %v", l.days, err)
		}
		return l.days[0].Upload
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ticks := make(chan time.Time)
	done := make(chan struct{})
	count := func(up session.Counter) {
		srv.trafficLog.mu.Lock()
		defer srv.trafficLog.mu.Unlock()
		srv.trafficLog.add(time.Now(), totals("a", up, 0))
	}
	go func() {
		defer close(done)
		srv.CountTraffic(ctx, path, ticks, func(err error) { t.Error(err) })
	}()
	ticks <- time.Now() // the file has been looked for
	count(1)
	ticks <- time.Now()
	ticks <- time.Now() // the tick before has been handled
	if got := saved(); got != 1 {
		t.Fatalf("saved %d after the session, want 1", got)
	}
	count(3)
	cancel()
	<-done
	if got := saved(); got != 3 {
		t.Fatalf("saved %d at the end, want 3", got)
	}
}
