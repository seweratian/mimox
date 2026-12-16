package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/seweratian/mimox/controlplane/session"
)

type logReader interface {
	StreamLogs(context.Context, string, func(string, string)) error
}
type logEvent struct {
	Seq     uint64 `json:"seq,string"`
	Time    int64  `json:"timeMs,string"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// One lossy ring per deployment. A dead client cannot leave a stream running
// indefinitely. Replaced subscriptions cannot append to the new generation.
type logBuffer struct {
	sync.Mutex
	deployment  string
	serial, seq uint64
	rows        []logEvent
	cancel      context.CancelFunc
	expires     *time.Timer
	failed      bool
}

func (b *logBuffer) subscribe(src logReader, id string) {
	if b.deployment != id {
		if b.cancel != nil {
			b.cancel()
			b.expires.Stop()
		}
		b.deployment = id
		b.rows = nil
		b.seq = 0
		b.cancel = nil
		b.failed = false
	}
	if b.cancel != nil {
		b.expires.Reset(30 * time.Second)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.serial++
	serial := b.serial
	b.expires = time.AfterFunc(30*time.Second, cancel)
	go func() {
		defer cancel()
		err := src.StreamLogs(ctx, id, func(level, msg string) {
			// The engine logs provider URLs and proxy errors as it
			// meets them; no credential they echo reaches a client.
			msg = session.SanitizeEngineMessage(msg)
			if len(msg) > 4096 {
				msg = strings.Clone(msg[:4096])
				for !utf8.ValidString(msg) {
					msg = msg[:len(msg)-1]
				}
			}
			b.Lock()
			defer b.Unlock()
			if b.serial != serial || ctx.Err() != nil {
				return
			}
			if len(b.rows) == 256 {
				b.rows = b.rows[1:]
			}
			b.seq++
			b.rows = append(b.rows, logEvent{b.seq, time.Now().UnixMilli(), level, msg})
		})
		b.Lock()
		defer b.Unlock()
		if b.serial == serial {
			b.expires.Stop()
			b.cancel = nil
			b.failed = err != nil && ctx.Err() == nil
		}
	}()
}

func (s *Server) sessionLogs(w http.ResponseWriter, r *http.Request) {
	var after uint64
	if v, ok := r.URL.Query()["after"]; ok {
		n, err := strconv.ParseUint(v[0], 10, 64)
		if len(v) != 1 || err != nil {
			invalidEdit(w, "invalid log cursor")
			return
		}
		after = n
	}
	snap, ok := s.runtimeActive(w, r)
	if !ok {
		return
	}
	src, ok := s.runtime.(logReader)
	if !ok {
		fail(w, 503, "RuntimeUnsupported", "logs unavailable")
		return
	}
	id := snap.Active.ID
	b := &s.logs
	b.Lock()
	b.subscribe(src, id)
	rows := []logEvent{}
	reset := after > b.seq || len(b.rows) > 0 && after < b.rows[0].Seq-1
	for _, row := range b.rows {
		if reset || row.Seq > after {
			rows = append(rows, row)
		}
	}
	next, failed := b.seq, b.failed
	b.failed = false
	b.Unlock()
	if !s.runtimeResult(w, snap, nil) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]any{"deploymentId": id, "entries": rows, "next": strconv.FormatUint(next, 10), "reset": reset, "streamFailed": failed})
}
