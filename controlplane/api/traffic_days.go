package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/session"
)

const (
	trafficDaysKept = 31
	// trafficSaveEvery spares the flash of a router during a session; a
	// crash loses at most this much of the count.
	trafficSaveEvery = 10 * time.Minute
)

// dayTraffic is what went through the engine on one day of the daemon's
// time zone.
type dayTraffic struct {
	Day      string          `json:"day"`
	Upload   session.Counter `json:"upload"`
	Download session.Counter `json:"download"`
}

// trafficLog adds up the engine's totals, which start at zero with each
// deployment, by day.
type trafficLog struct {
	mu   sync.Mutex
	days []dayTraffic // oldest first
	// The totals already counted of the deployment last seen.
	deployment string
	up, down   session.Counter
	unsaved    bool
}

// add counts what snap has transferred since the last call. The caller
// holds mu since before it read snap, so that totals come in order.
func (l *trafficLog) add(now time.Time, snap session.ConnectionsSnapshot) {
	if snap.DeploymentID != l.deployment {
		l.deployment, l.up, l.down = snap.DeploymentID, 0, 0
	}
	up, down := max(snap.UploadTotal-l.up, 0), max(snap.DownloadTotal-l.down, 0)
	l.up, l.down = snap.UploadTotal, snap.DownloadTotal
	if up == 0 && down == 0 {
		return
	}
	day := now.Format(time.DateOnly)
	// A router's clock can be wrong until it has reached a time server, so
	// today need not be the last day.
	i, found := slices.BinarySearchFunc(l.days, day, func(d dayTraffic, day string) int { return strings.Compare(d.Day, day) })
	if !found {
		l.days = slices.Insert(l.days, i, dayTraffic{Day: day})
	}
	l.days[i].Upload += up
	l.days[i].Download += down
	l.days = l.days[max(len(l.days)-trafficDaysKept, 0):]
	l.unsaved = true
}

func (l *trafficLog) load(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the daily traffic: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := json.Unmarshal(data, &l.days); err != nil {
		l.days = nil
		return fmt.Errorf("decode the daily traffic: %w", err)
	}
	return nil
}

func (l *trafficLog) save(path string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.unsaved {
		return nil
	}
	data, err := json.Marshal(l.days)
	if err != nil {
		return err
	}
	if err := localhost.WritePrivate(path, data); err != nil {
		return err
	}
	l.unsaved = false
	return nil
}

// CountTraffic keeps the daily traffic in the file at path: it counts at
// each tick and saves from time to time, after a session and when ctx ends.
func (s *Server) CountTraffic(ctx context.Context, path string, ticks <-chan time.Time, onError func(error)) {
	if err := s.trafficLog.load(path); err != nil {
		onError(err)
	}
	save := func() {
		if err := s.trafficLog.save(path); err != nil {
			onError(err)
		}
	}
	defer save()
	saved := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticks:
			s.countTraffic(ctx, now)
			if s.coordinator.ActiveDeployment() == nil || now.Sub(saved) >= trafficSaveEvery {
				save()
				saved = now
			}
		}
	}
}

// countTraffic counts up to now. A failed read is made up by the next one.
func (s *Server) countTraffic(ctx context.Context, now time.Time) {
	inspector, ok := s.runtime.(RuntimeInspector)
	if !ok {
		return
	}
	s.trafficLog.mu.Lock()
	defer s.trafficLog.mu.Unlock()
	active := s.coordinator.ActiveDeployment()
	if active == nil {
		return
	}
	snap, err := inspector.Connections(ctx, active.ID)
	if err != nil {
		return
	}
	snap.DeploymentID = active.ID
	s.trafficLog.add(now, snap)
}

func (s *Server) trafficDays(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	s.countTraffic(r.Context(), now)
	s.trafficLog.mu.Lock()
	days := append([]dayTraffic{}, s.trafficLog.days...)
	s.trafficLog.mu.Unlock()
	respond(w, http.StatusOK, struct {
		// Today is the current day where the daemon runs, a router perhaps.
		Today string       `json:"today"`
		Days  []dayTraffic `json:"days"`
	}{now.Format(time.DateOnly), days})
}
