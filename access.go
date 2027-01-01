// access.go limits what other devices on the network may do, and answers the
// Roku channel's "where is the server?" broadcast.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
)

// The Roku broadcasts to discoveryPorts UDP ports from discoveryPort on, so that
// several servers on one computer can each have their own. Keep in sync with
// roku/components/DiscoveryTask.brs.
const (
	discoveryPort  = 8089
	discoveryPorts = 10
	discoveryQuery = "VIDEO_MANGER_DISCOVER"
)

func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLocalNetwork(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// viewerWrite matches the only changes a viewer may make: resume position,
// watched and rating.
var viewerWrite = regexp.MustCompile(`^/videos/(\d+/(progress|watched|rating)|batch-progress)$`)

// rokuRead matches everything the Roku channel fetches.
var rokuRead = regexp.MustCompile(`^/(info|roku/(poll|update)|video/\d+|hls/.+|videos/\d+/(thumbnail|subs/[^/]+)|` +
	`api/(videos|browse|home|random|shows|tags|recently-watched)(/.*)?)$`)

func isRead(r *http.Request) bool { return r.Method == http.MethodGet || r.Method == http.MethodHead }

func isRokuRequest(r *http.Request) bool {
	if isRead(r) {
		return rokuRead.MatchString(r.URL.Path)
	}
	// handleRokuUpdate itself turns away everyone but the Roku.
	return r.Method == http.MethodPost && (viewerWrite.MatchString(r.URL.Path) || r.URL.Path == "/roku/update")
}

// trustedHost reports whether a Host header names this machine directly.
// Anything else reaching loopback is a website using DNS tricks.
func trustedHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || net.ParseIP(host) != nil
}

// lanMiddleware lets other devices browse and watch but not manage the library.
// Managing needs the PC itself, or a password when one is configured.
func (s *server) lanMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.restrictLAN {
			next.ServeHTTP(w, r)
			return
		}
		if !trustedHost(r.Host) {
			http.Error(w, "unrecognised host name", http.StatusForbidden)
			return
		}
		// Block other websites from driving this server through the browser.
		if o := r.Header.Get("Origin"); o != "" && !isRead(r) {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				http.Error(w, "cross-site request blocked", http.StatusForbidden)
				return
			}
		}
		if s.passwordHash == nil && !isLoopback(r) {
			p := r.URL.Path
			private := p == "/fs" || p == "/settings"
			if private || (!isRead(r) && !isRokuRequest(r)) {
				http.Error(w, "Changes can only be made on the PC running Video Manger.", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// canManage reports whether lanMiddleware would let this client change the
// library, so pages can leave out buttons that would fail.
func (s *server) canManage(r *http.Request) bool {
	return !s.restrictLAN || s.passwordHash != nil || isLoopback(r)
}

// rokuAllowed reports whether a password-protected server should serve this
// request without a login: the Roku has no way to enter one.
func (s *server) rokuAllowed(r *http.Request) bool {
	if !isLocalNetwork(r) || !isRokuRequest(r) {
		return false
	}
	v, _ := s.store.GetSetting(r.Context(), "roku_enabled")
	return v == "true"
}

// startDiscovery answers Roku broadcasts until ctx is cancelled. The Roku takes
// the address from the reply packet, so only the port needs to be sent.
func startDiscovery(ctx context.Context, httpPort string, sharing func() bool) {
	conn, err := listenDiscovery()
	if err != nil {
		slog.Warn("Roku discovery unavailable", "err", err)
		return
	}
	go func() {
		<-ctx.Done()
		conn.Close() //nolint:errcheck
	}()
	name, _ := os.Hostname()
	reply := []byte("VIDEO_MANGER " + httpPort + " " + name)
	buf := make([]byte, 256)
	for {
		n, from, err := conn.ReadFrom(buf)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			continue // Windows reports unrelated ICMP errors here
		}
		if strings.TrimSpace(string(buf[:n])) == discoveryQuery && sharing() {
			conn.WriteTo(reply, from) //nolint:errcheck
		}
	}
}

// listenDiscovery takes the first discovery port no other server is using.
func listenDiscovery() (conn net.PacketConn, err error) {
	for i := range discoveryPorts {
		if conn, err = net.ListenPacket("udp4", fmt.Sprintf(":%d", discoveryPort+i)); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// libraryID identifies this library to the Roku, which may find several servers
// and whose address for one may come to belong to another.
func (s *server) libraryID(ctx context.Context) string {
	s.libraryIDMu.Lock()
	defer s.libraryIDMu.Unlock()
	id, _ := s.store.GetSetting(ctx, "library_id")
	if id == "" {
		id = newToken()
		if err := s.store.SaveSettings(ctx, map[string]string{"library_id": id}); err != nil {
			slog.Warn("save library id", "err", err)
			return ""
		}
	}
	return id
}

// libraryName tells libraries apart for people, e.g. "Movies, Shows".
func (s *server) libraryName(ctx context.Context) string {
	dirs, _ := s.store.ListDirectories(ctx)
	var names []string
	for _, d := range dirs {
		if n := folderLabel(d.Path); !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	switch {
	case len(names) == 0:
		return "Empty library"
	case len(names) > 3:
		return fmt.Sprintf("%s and %d more", strings.Join(names[:3], ", "), len(names)-3)
	}
	return strings.Join(names, ", ")
}

// wakeMACs lists hardware addresses the Roku can send a wake-up packet to.
func wakeMACs() []string {
	macs := []string{}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || len(i.HardwareAddr) != 6 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				macs = append(macs, i.HardwareAddr.String())
				break
			}
		}
	}
	return macs
}
