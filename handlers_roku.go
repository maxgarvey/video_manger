// handlers_roku.go – cast-to-Roku endpoints.
//
// POST /roku/cast/{id}  – web UI queues a video to be played on the Roku, and
//
//	opens the channel there if it isn't running.
//
// GET  /roku/poll       – Roku calls this; receives the pending video (once)
//
//	and returns 204 when the queue is empty.
//
// GET  /roku/connected  – returns 200 if a video can be cast, 204 if not.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"
)

const (
	rokuLivePeriod   = 6 * time.Second // Roku polls every 2 s; 6 s = 3 missed polls
	rokuReachEvery   = 30 * time.Second
	castWait         = 30 * time.Second
	castWaitLaunched = 2 * time.Minute // the channel has to start and find this server
)

// rokuDisabled checks the roku_enabled setting; returns true (and writes 404)
// when Roku connectivity is turned off.
func (s *server) rokuDisabled(w http.ResponseWriter, r *http.Request) bool {
	v, _ := s.store.GetSetting(r.Context(), "roku_enabled")
	if v != "true" {
		http.NotFound(w, r)
		return true
	}
	return false
}

// handleRokuCast queues a video for the Roku to pick up.
// The Roku polls /roku/poll every few seconds; the command expires if the Roku
// never fetches it.
func (s *server) handleRokuCast(w http.ResponseWriter, r *http.Request) {
	if s.rokuDisabled(w, r) {
		return
	}
	id, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	s.castMu.Lock()
	live := time.Since(s.castLastPoll) <= rokuLivePeriod
	wait := castWait
	if !live {
		wait = castWaitLaunched
	}
	s.castVideoID = id
	s.castExpires = time.Now().Add(wait)
	s.castMu.Unlock()

	// Without a known Roku, wait for the channel to be opened by hand.
	if ip, _ := s.store.GetSetting(r.Context(), "roku_ip"); !live && ip != "" {
		if err := s.launchOnRoku(r.Context(), ip); err != nil {
			slog.Warn("open the Roku channel", "err", err)
			// Or it would start playing whenever the channel is next opened.
			s.castMu.Lock()
			if s.castVideoID == id {
				s.castVideoID = 0
			}
			s.castMu.Unlock()
			msg := "The Roku isn't answering. Check that it's on, or open Video Manger there yourself."
			var refused rokuRefused
			if errors.As(err, &refused) {
				msg = refused.Error()
			}
			http.Error(w, msg, http.StatusBadGateway)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// launchOnRoku opens the sideloaded channel, which always has the id "dev", and
// tells it which server to use: it may have been on another one last time.
func (s *server) launchOnRoku(ctx context.Context, ip string) error {
	if !s.rokuIsKnown(ctx, ip) {
		return errors.New("no answer from the known Roku")
	}
	// Connecting a UDP socket sends nothing; it only picks the local address.
	conn, err := net.Dial("udp", net.JoinHostPort(ip, rokuECPPort))
	if err != nil {
		return err
	}
	self, _, _ := net.SplitHostPort(conn.LocalAddr().String())
	conn.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := url.Values{"server": {"http://" + net.JoinHostPort(self, s.port)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.rokuURL(ip, rokuECPPort, "/launch/dev?"+q.Encode()), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close() //nolint:errcheck
	switch {
	case resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return rokuRefused("The Roku didn't allow this. On the Roku, check Settings > System > Advanced system settings > Control by mobile apps.")
	case resp.StatusCode == http.StatusNotFound:
		return rokuRefused("Video Manger isn't installed on the Roku.")
	}
	return fmt.Errorf("the Roku answered %s", resp.Status)
}

// rokuIsKnown reports whether the device at ip is the Roku seen before, and not
// another one that has been given its address.
func (s *server) rokuIsKnown(ctx context.Context, ip string) bool {
	serial, err := s.rokuSerial(ctx, ip)
	if err != nil {
		return false
	}
	known, _ := s.store.GetSetting(ctx, "roku_serial")
	return serial == known
}

// rokuReachable reports whether the known Roku is on and may connect. Pages ask every few
// seconds, so the answer is kept for a while.
func (s *server) rokuReachable(ctx context.Context) bool {
	ip, _ := s.store.GetSetting(ctx, "roku_ip")
	if ip == "" || !s.sharing.on() {
		return false
	}
	u := &s.rokuUpdate
	u.mu.Lock()
	on, fresh := u.reachable, time.Since(u.reachedAt) < rokuReachEvery
	u.mu.Unlock()
	if fresh {
		return on
	}
	on = s.rokuIsKnown(ctx, ip)
	if ctx.Err() != nil {
		return false // the page went away, which says nothing about the Roku
	}
	u.mu.Lock()
	u.reachable, u.reachedAt = on, time.Now()
	u.mu.Unlock()
	return on
}

// handleRokuConnected returns 200 if the channel is running ("connected") or can
// be opened, or 204 if not.  The web UI polls this to show/hide the Cast button.
func (s *server) handleRokuConnected(w http.ResponseWriter, r *http.Request) {
	if s.rokuDisabled(w, r) {
		return
	}
	s.castMu.Lock()
	last := s.castLastPoll
	s.castMu.Unlock()
	live := time.Since(last) <= rokuLivePeriod
	if !live && !s.rokuReachable(r.Context()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, map[string]bool{"connected": live})
}

// handleRokuPoll is called by the Roku app on a short interval.
// Returns the pending video as JSON and clears the queue, or 204 if empty.
func (s *server) handleRokuPoll(w http.ResponseWriter, r *http.Request) {
	if s.rokuDisabled(w, r) {
		return
	}
	s.noteRoku(r)
	s.castMu.Lock()
	s.castLastPoll = time.Now()
	id := s.castVideoID
	expires := s.castExpires
	if id != 0 {
		s.castVideoID = 0
	}
	s.castMu.Unlock()

	if id == 0 || time.Now().After(expires) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	v, err := s.store.GetVideo(r.Context(), id)
	if err != nil {
		http.Error(w, "video not found", http.StatusNotFound)
		return
	}
	writeJSON(w, videoToAPI(v))
}
