// roku_update.go – updates the Roku channel from this computer.
//
// The channel is sideloaded, so the Roku cannot fetch new versions by itself,
// but a computer that knows its developer password can install one. The channel
// is built into this binary, so the two always match.
//
// GET  /roku/update           – versions, and how an update is going
// POST /roku/update           – install (from this computer or the Roku itself)
// POST /roku/update/password  – save the developer password (this computer only)
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // digest authentication on the Roku requires it
	"embed"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed roku/manifest roku/source roku/components roku/images
var rokuFS embed.FS

const (
	rokuECPPort     = "8060" // device information
	rokuWebPort     = "80"   // developer installer
	rokuLookupEvery = time.Minute
	rokuInstallMax  = 2 * time.Minute
)

var errRokuPassword = errors.New("the Roku didn't accept that password")

// rokuUpdate is the state of finding and updating the Roku.
type rokuUpdate struct {
	mu       sync.Mutex
	running  bool
	err      string               // why the last update failed
	lookedUp map[string]time.Time // addresses recently checked for being a Roku

	reachable bool // whether the known Roku was on at reachedAt; see rokuReachable
	reachedAt time.Time

	ecpPort, webPort string // overridden in tests
}

// packageRoku zips the channel, with the manifest at the top level.
func packageRoku() ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := fs.WalkDir(rokuFS, "roku", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := rokuFS.ReadFile(p)
		if err != nil {
			return err
		}
		w, err := zw.Create(strings.TrimPrefix(p, "roku/"))
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

var manifestVersion = regexp.MustCompile(`(?m)^(major|minor|build)_version=(\d+)`)

// bundledRokuVersion is the version of the channel in this binary, like "1.3.1".
func bundledRokuVersion() string {
	manifest, _ := rokuFS.ReadFile("roku/manifest")
	parts := map[string]string{}
	for _, m := range manifestVersion.FindAllStringSubmatch(string(manifest), -1) {
		parts[m[1]] = m[2]
	}
	v := rokuVersion(parts["major"] + "." + parts["minor"] + "." + parts["build"])
	return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
}

// rokuVersion parses "1.3.00001". Missing or odd parts count as 0, so a channel
// from before versions were reported is older than any other.
func rokuVersion(s string) (v [3]int) {
	for i, p := range strings.SplitN(s, ".", 3) {
		v[i], _ = strconv.Atoi(p)
	}
	return v
}

func rokuOlder(installed, latest string) bool {
	a, b := rokuVersion(installed), rokuVersion(latest)
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func remoteIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func (s *server) rokuURL(ip, port, path string) string {
	if port == rokuECPPort && s.rokuUpdate.ecpPort != "" {
		port = s.rokuUpdate.ecpPort
	}
	if port == rokuWebPort && s.rokuUpdate.webPort != "" {
		port = s.rokuUpdate.webPort
	}
	return "http://" + net.JoinHostPort(ip, port) + path
}

// rokuSerial returns the serial number of the Roku at ip.
func (s *server) rokuSerial(ctx context.Context, ip string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.rokuURL(ip, rokuECPPort, "/query/device-info"), nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	var info struct {
		Serial string `xml:"serial-number"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return "", err
	}
	if info.Serial == "" {
		return "", errors.New("not a Roku")
	}
	return info.Serial, nil
}

// noteRoku remembers the address and channel version of the Roku making r. The
// first Roku seen is the one that gets updates; it is recognised by its serial
// number when its address changes, so no other device can take its place.
func (s *server) noteRoku(r *http.Request) {
	ctx := r.Context()
	ip := remoteIP(r)
	saved, _ := s.store.GetSetting(ctx, "roku_ip")
	pairs := map[string]string{}
	if ip != saved {
		u := &s.rokuUpdate
		u.mu.Lock()
		recent := time.Since(u.lookedUp[ip]) < rokuLookupEvery
		if !recent {
			if u.lookedUp == nil {
				u.lookedUp = map[string]time.Time{}
			}
			u.lookedUp[ip] = time.Now()
		}
		u.mu.Unlock()
		if recent {
			return
		}
		serial, err := s.rokuSerial(ctx, ip)
		if err != nil {
			return
		}
		if known, _ := s.store.GetSetting(ctx, "roku_serial"); known != "" && known != serial {
			return
		}
		pairs["roku_ip"], pairs["roku_serial"] = ip, serial
	}
	version := r.URL.Query().Get("version")
	if version == "" {
		version = "0"
	}
	if v, _ := s.store.GetSetting(ctx, "roku_version"); v != version {
		pairs["roku_version"] = version
	}
	if len(pairs) > 0 {
		if err := s.store.SaveSettings(ctx, pairs); err != nil {
			slog.Warn("remember Roku", "err", err)
		}
	}
}

type rokuUpdateStatus struct {
	Address   string `json:"address"`   // "" until the channel has connected
	Installed string `json:"installed"` // "0" for a channel too old to say
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	Ready     bool   `json:"ready"` // the developer password is saved
	Updating  bool   `json:"updating"`
	Error     string `json:"error"`
}

func (s *server) rokuUpdateStatus(ctx context.Context) rokuUpdateStatus {
	st := rokuUpdateStatus{Latest: bundledRokuVersion()}
	st.Address, _ = s.store.GetSetting(ctx, "roku_ip")
	st.Installed, _ = s.store.GetSetting(ctx, "roku_version")
	password, _ := s.store.GetSetting(ctx, "roku_password")
	st.Ready = password != ""
	st.Available = st.Address != "" && rokuOlder(st.Installed, st.Latest)
	s.rokuUpdate.mu.Lock()
	st.Updating, st.Error = s.rokuUpdate.running, s.rokuUpdate.err
	s.rokuUpdate.mu.Unlock()
	return st
}

func (s *server) handleRokuUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if s.rokuDisabled(w, r) {
		return
	}
	// The channel says which version it is; the settings page doesn't.
	if r.URL.Query().Has("version") {
		s.noteRoku(r)
	}
	writeJSON(w, s.rokuUpdateStatus(r.Context()))
}

func (s *server) handleRokuUpdate(w http.ResponseWriter, r *http.Request) {
	if s.rokuDisabled(w, r) {
		return
	}
	st := s.rokuUpdateStatus(r.Context())
	if !isLoopback(r) && (st.Address == "" || remoteIP(r) != st.Address) {
		http.Error(w, "Only the PC running Video Manger or the Roku itself can start this.", http.StatusForbidden)
		return
	}
	if !st.Ready || !st.Available {
		http.Error(w, "There is nothing to update, or the Roku's password is missing.", http.StatusConflict)
		return
	}
	u := &s.rokuUpdate
	u.mu.Lock()
	start := !u.running
	if start {
		u.running, u.err = true, ""
	}
	u.mu.Unlock()
	if start {
		// Installing closes the channel, so the Roku can't wait for the result.
		go s.runRokuUpdate(st)
	}
	st.Updating, st.Error = true, ""
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, st)
}

func (s *server) runRokuUpdate(st rokuUpdateStatus) {
	ctx, cancel := context.WithTimeout(context.Background(), rokuInstallMax)
	defer cancel()
	err := s.installOnRoku(ctx, st.Address)
	if err == nil {
		slog.Info("Roku channel updated", "from", st.Installed, "to", st.Latest)
		err = s.store.SaveSettings(ctx, map[string]string{"roku_version": st.Latest})
	}
	msg := ""
	if err != nil {
		slog.Warn("Roku channel update failed", "err", err)
		msg = "The Roku couldn't be reached. Check that it's on and in developer mode."
		var refused rokuRefused
		switch {
		case errors.Is(err, errRokuPassword):
			msg = "The Roku didn't accept the saved password. Enter it again in Settings on your PC."
		case errors.As(err, &refused):
			msg = "The Roku refused the update: " + refused.Error()
		}
	}
	s.rokuUpdate.mu.Lock()
	s.rokuUpdate.running, s.rokuUpdate.err = false, msg
	s.rokuUpdate.mu.Unlock()
}

// rokuRefused is the installer's own explanation.
type rokuRefused string

func (e rokuRefused) Error() string { return string(e) }

func (s *server) installOnRoku(ctx context.Context, ip string) error {
	// The address may have passed to another device since it was saved.
	serial, err := s.rokuSerial(ctx, ip)
	if err != nil {
		return err
	}
	if known, _ := s.store.GetSetting(ctx, "roku_serial"); serial != known {
		return errors.New("a different device now has the Roku's address")
	}
	channel, err := packageRoku()
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	form.WriteField("mysubmit", "Install") //nolint:errcheck // a Buffer cannot fail
	part, err := form.CreateFormFile("archive", "video_manger_roku.zip")
	if err != nil {
		return err
	}
	part.Write(channel) //nolint:errcheck
	form.Close()        //nolint:errcheck

	password, _ := s.store.GetSetting(ctx, "roku_password")
	page, err := s.rokuDeveloperRequest(ctx, ip, password, http.MethodPost, "/plugin_install", form.FormDataContentType(), body.Bytes())
	if err != nil {
		return err
	}
	return rokuInstallResult(page)
}

var rokuFailure = regexp.MustCompile(`(?i)(install failure[^<'"\n]*|compilation failed[^<'"\n]*)`)

// rokuInstallResult reads the page the installer answers with, which has status
// 200 even when the channel was turned down.
func rokuInstallResult(page string) error {
	if m := rokuFailure.FindString(page); m != "" {
		return rokuRefused(strings.TrimSpace(m))
	}
	return nil
}

// rokuDeveloperRequest talks to the Roku's developer installer, which uses
// digest authentication: the password itself is never sent.
func (s *server) rokuDeveloperRequest(ctx context.Context, ip, password, method, path, contentType string, body []byte) (string, error) {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(method, auth string, body []byte) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, s.rokuURL(ip, rokuWebPort, path), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if len(body) > 0 {
			req.Header.Set("Content-Type", contentType)
		}
		return client.Do(req)
	}

	resp, err := send(method, "", nil)
	if err != nil {
		return "", err
	}
	resp.Body.Close() //nolint:errcheck
	challenge := resp.Header.Get("WWW-Authenticate")
	if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(challenge, "Digest ") {
		return "", fmt.Errorf("unexpected answer from the Roku installer: %s", resp.Status)
	}
	resp, err = send(method, digestAuth(challenge, "rokudev", password, method, path, newToken()), body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode == http.StatusUnauthorized {
		return "", errRokuPassword
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the Roku installer answered %s", resp.Status)
	}
	return string(page), nil
}

var digestParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

// digestAuth answers an MD5, qop="auth" challenge (RFC 2617), the only kind
// Rokus send.
func digestAuth(challenge, user, password, method, uri, cnonce string) string {
	p := map[string]string{}
	for _, m := range digestParam.FindAllStringSubmatch(challenge, -1) {
		p[m[1]] = m[2]
	}
	h := func(s string) string {
		sum := md5.Sum([]byte(s)) //nolint:gosec
		return hex.EncodeToString(sum[:])
	}
	const nc = "00000001"
	response := h(strings.Join([]string{
		h(user + ":" + p["realm"] + ":" + password), p["nonce"], nc, cnonce, "auth", h(method + ":" + uri),
	}, ":"))
	auth := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", qop=auth, nc=%s, cnonce="%s", response="%s"`,
		user, p["realm"], p["nonce"], uri, nc, cnonce, response)
	if p["opaque"] != "" {
		auth += fmt.Sprintf(`, opaque="%s"`, p["opaque"])
	}
	return auth
}

// handleRokuPassword checks the developer password with the Roku and saves it.
func (s *server) handleRokuPassword(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) {
		http.Error(w, "This can only be changed on the PC running Video Manger.", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	password := r.FormValue("password")
	ip, _ := s.store.GetSetting(ctx, "roku_ip")
	if password == "" || ip == "" {
		http.Error(w, "Open Video Manger on the Roku first, then enter its password.", http.StatusBadRequest)
		return
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := s.rokuDeveloperRequest(checkCtx, ip, password, http.MethodGet, "/plugin_install", "", nil)
	if errors.Is(err, errRokuPassword) {
		http.Error(w, "The Roku didn't accept that password.", http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		slog.Warn("check Roku password", "err", err)
		http.Error(w, "The Roku isn't answering. Check that it's on and in developer mode.", http.StatusBadGateway)
		return
	}
	if err := s.store.SaveSettings(ctx, map[string]string{"roku_password": password}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.rokuUpdate.mu.Lock()
	s.rokuUpdate.err = ""
	s.rokuUpdate.mu.Unlock()
	writeJSON(w, s.rokuUpdateStatus(ctx))
}
