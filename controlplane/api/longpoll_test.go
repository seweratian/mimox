package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestResultAndWatchHoldUntilTheSessionChanges(t *testing.T) {
	srv, store := testAPI(t)
	release := make(chan struct{})
	setCoordinator(t, srv, store, &testDriver{stopGate: release}, session.State{})
	var hello struct {
		LongPoll bool `json:"longPoll"`
	}
	call(t, srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, &hello)
	if !hello.LongPoll {
		t.Fatal("hello does not advertise long polls")
	}
	var snap session.Snapshot
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snap)
	request := session.Request{ClientID: "client", RequestID: "stop", CatalogEpoch: snap.CatalogEpoch, ExpectedGeneration: snap.Generation, Command: "stop"}
	var accepted session.Receipt
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, &accepted)
	watch := func(after session.Counter, wait bool) []session.Event {
		t.Helper()
		path := "/v1/session/watch?instanceId=" + url.QueryEscape(snap.InstanceID) + "&after=" + strconv.FormatInt(int64(after), 10)
		if wait {
			path += "&wait=true"
		}
		var events []session.Event
		call(t, srv, http.MethodGet, path, nil, http.StatusOK, &events)
		return events
	}
	admitted := watch(snap.EventSeq, false)
	if len(admitted) != 1 {
		t.Fatalf("admission events = %+v", admitted)
	}
	cursor := admitted[0].EventSeq

	// The stop is held: a spent long-poll budget answers with the state as
	// it stands, not with a timeout error.
	saved := longPoll
	t.Cleanup(func() { longPoll = saved })
	longPoll = 20 * time.Millisecond
	if events := watch(cursor, true); len(events) != 0 {
		t.Fatalf("watch with nothing new = %+v", events)
	}
	var held session.Receipt
	call(t, srv, http.MethodPost, "/v1/session/result", ResultRequest{ClientID: "client", RequestID: "stop",
		CatalogEpoch: snap.CatalogEpoch, Wait: true}, http.StatusOK, &held)
	if held.Status != session.Accepted {
		t.Fatalf("held receipt = %+v", held)
	}

	// Both a waiting watch and a waiting result are open when the stop is
	// released; each must answer with the settled state.
	longPoll = 3 * time.Second
	watched := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/v1/session/watch?instanceId="+url.QueryEscape(snap.InstanceID)+
			"&after="+strconv.FormatInt(int64(cursor), 10)+"&wait=true", nil)
		r.Header.Set("Authorization", "Bearer test-token")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		watched <- rec
	}()
	timer := time.AfterFunc(50*time.Millisecond, func() { close(release) })
	t.Cleanup(func() { timer.Stop() })
	if got := getTerminal(t, srv, request); got.Status != session.Succeeded {
		t.Fatalf("waited receipt = %+v", got)
	}
	rec := <-watched
	var events []session.Event
	if err := json.Unmarshal(rec.Body.Bytes(), &events); rec.Code != http.StatusOK || err != nil || len(events) == 0 ||
		events[len(events)-1].Receipt == nil || events[len(events)-1].Receipt.Status != session.Succeeded {
		t.Fatalf("watch while the stop settles = %d %s", rec.Code, rec.Body.String())
	}
}
