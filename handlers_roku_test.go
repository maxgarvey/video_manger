package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func enableRoku(t *testing.T, srv *server) {
	t.Helper()
	if err := srv.store.SaveSettings(context.Background(), map[string]string{"roku_enabled": "true"}); err != nil {
		t.Fatalf("enable roku: %v", err)
	}
}

func TestHandleRokuPoll_EmptyQueue(t *testing.T) {
	srv := newTestServer(t)
	enableRoku(t, srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/roku/poll", nil)
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 when queue empty, got %d", rec.Code)
	}
}

func TestHandleRokuCast_And_Poll(t *testing.T) {
	srv := newTestServer(t)
	enableRoku(t, srv)
	ctx := context.Background()
	d, _ := srv.store.AddDirectory(ctx, "/videos")
	v, _ := srv.store.UpsertVideo(ctx, d.ID, d.Path, "film.mp4")

	// Cast the video.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/roku/cast/"+itoa(v.ID), nil)
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("cast: expected 204, got %d", rec.Code)
	}

	// Poll should return the video.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/roku/poll", nil)
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("poll: expected 200 with queued video, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "film.mp4") {
		t.Error("expected video in poll response")
	}

	// Second poll should return 204 (queue cleared).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/roku/poll", nil)
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("second poll: expected 204 (cleared), got %d", rec.Code)
	}
}

func TestHandleRokuConnected_NotPolledRecently(t *testing.T) {
	srv := newTestServer(t)
	enableRoku(t, srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/roku/connected", nil)
	srv.routes().ServeHTTP(rec, req)
	// No recent poll → 204.
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 when not recently polled, got %d", rec.Code)
	}
}

func TestHandleRokuConnected_AfterPoll(t *testing.T) {
	srv := newTestServer(t)
	enableRoku(t, srv)

	// Trigger a poll so castLastPoll is updated.
	srv.routes().ServeHTTP(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/roku/poll", nil))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/roku/connected", nil)
	srv.routes().ServeHTTP(rec, req)
	// Should be 200 {"connected":true} within the live period.
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after recent poll, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "true") {
		t.Error("expected connected:true in response")
	}
}

func TestHandleRokuCast_BadID(t *testing.T) {
	srv := newTestServer(t)
	enableRoku(t, srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/roku/cast/notanid", nil)
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad ID, got %d", rec.Code)
	}
}

func TestHandleRokuCast_OpensChannel(t *testing.T) {
	srv, roku := newRokuTest(t)
	srv.sharing.set(true)
	srv.port = "8080"
	ctx := context.Background()
	v := addTestVideo(t, srv, t.TempDir()+"/film.mp4")
	call := func(method, path string) (int, string) {
		rec := do(srv, method, path, fromPC, nil)
		return rec.Code, rec.Body.String()
	}
	cast := "/roku/cast/" + itoa(v.ID)

	if code, _ := call("GET", "/roku/connected"); code != http.StatusNoContent {
		t.Errorf("no Roku seen yet: connected %d", code)
	}
	srv.store.SaveSettings(ctx, map[string]string{"roku_ip": "127.0.0.1", "roku_serial": "X1"}) //nolint:errcheck
	if code, body := call("GET", "/roku/connected"); code != http.StatusOK || !strings.Contains(body, "false") {
		t.Errorf("Roku on, channel closed: %d %s", code, body)
	}

	// A refused cast is explained, and doesn't play later.
	roku.refuse = http.StatusForbidden
	if code, body := call("POST", cast); code != http.StatusBadGateway || !strings.Contains(body, "Control by mobile apps") {
		t.Errorf("refused: %d %s", code, body)
	}
	if srv.castVideoID != 0 {
		t.Error("refused cast still queued")
	}

	roku.refuse = 0
	if code, body := call("POST", cast); code != http.StatusNoContent {
		t.Fatalf("cast: %d %s", code, body)
	}
	if roku.launched != "http://127.0.0.1:8080" {
		t.Errorf("launched with server %q", roku.launched)
	}
	if code, _ := call("GET", "/roku/poll"); code != http.StatusOK {
		t.Errorf("poll after launch: %d", code)
	}

	// Now that the channel is running, it must not be restarted.
	roku.launched = ""
	if code, _ := call("POST", cast); code != http.StatusNoContent || roku.launched != "" {
		t.Errorf("running channel: %d, launched %q", code, roku.launched)
	}

	// Another Roku has been given the address.
	srv.castLastPoll = time.Time{}
	roku.serial = "OTHER"
	if code, _ := call("POST", cast); code != http.StatusBadGateway || roku.launched != "" {
		t.Errorf("other Roku: %d, launched %q", code, roku.launched)
	}
}
