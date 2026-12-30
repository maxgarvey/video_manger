// sharing.go implements server mode: whether other devices on the network can
// reach this library at all. With it off, only this computer can connect.
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"sync"

	"github.com/grandcat/zeroconf"
)

const serverModeKey = "server_mode" // setting: "off", anything else means on

// sharing tracks connections from other devices so that switching server mode
// off also ends what they are already streaming. The zero value shares.
type sharing struct {
	mu        sync.Mutex
	off       bool
	conns     map[net.Conn]struct{}
	advertise func() (stop func()) // announces the server over mDNS; may be nil
	stopAds   func()
}

func (sh *sharing) on() bool {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return !sh.off
}

func (sh *sharing) set(on bool) {
	sh.mu.Lock()
	sh.off = !on
	if on {
		if sh.stopAds == nil && sh.advertise != nil {
			sh.stopAds = sh.advertise()
		}
		sh.mu.Unlock()
		return
	}
	stopAds := sh.stopAds
	sh.stopAds = nil
	for c := range sh.conns {
		go c.Close() //nolint:errcheck // TLS may wait on a slow peer
	}
	sh.conns = nil
	sh.mu.Unlock()
	if stopAds != nil {
		stopAds() // says goodbye on the network, which can take a moment
	}
}

// connState is the http.Server hook that turns other devices away.
func (sh *sharing) connState(c net.Conn, state http.ConnState) {
	if a, ok := c.RemoteAddr().(*net.TCPAddr); ok && a.IP.IsLoopback() {
		return
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	switch state {
	case http.StateNew:
		if sh.off {
			c.Close() //nolint:errcheck
			return
		}
		if sh.conns == nil {
			sh.conns = map[net.Conn]struct{}{}
		}
		sh.conns[c] = struct{}{}
	case http.StateClosed, http.StateHijacked:
		delete(sh.conns, c)
	}
}

// advertiseMDNS announces the plain HTTP port, so LAN devices can discover the
// server without TLS configuration.
func advertiseMDNS(port int) (stop func()) {
	mdns, err := zeroconf.Register("video-manger", "_http._tcp", "local.", port, nil, nil)
	if err != nil {
		slog.Warn("mDNS register failed", "err", err)
		return nil
	}
	return mdns.Shutdown
}

func (s *server) loadServerMode(ctx context.Context) {
	v, _ := s.store.GetSetting(ctx, serverModeKey)
	s.sharing.set(v != "off")
}

func (s *server) handleGetServerMode(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]bool{"on": s.sharing.on()})
}

// handleSetServerMode only answers this computer: another device switching it
// off would lock itself out.
func (s *server) handleSetServerMode(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) {
		http.Error(w, "Server mode can only be changed on the computer running Video Manger.", http.StatusForbidden)
		return
	}
	value := r.FormValue("on")
	if value != "true" && value != "false" {
		http.Error(w, "on must be true or false", http.StatusBadRequest)
		return
	}
	on := value == "true"
	setting := "on"
	if !on {
		setting = "off"
	}
	if err := s.store.SaveSettings(r.Context(), map[string]string{serverModeKey: setting}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.sharing.set(on)
	slog.Info("server mode changed", "on", on)
	s.handleGetServerMode(w, r)
}
