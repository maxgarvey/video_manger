package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// Both apps show the same number, and a channel left at an old one would never
// be offered to the TV. `npm version` sets both.
func TestRokuVersionMatchesApp(t *testing.T) {
	data, err := os.ReadFile("package.json")
	if err != nil {
		t.Fatal(err)
	}
	var app struct{ Version string }
	if err := json.Unmarshal(data, &app); err != nil {
		t.Fatal(err)
	}
	if got := bundledRokuVersion(); got != app.Version {
		t.Errorf("roku/manifest says %s but package.json says %s: run node scripts/roku-version.js", got, app.Version)
	}
}

func TestPackageRoku_ManifestAtTop(t *testing.T) {
	pkg, _ := packageRoku()
	zr, err := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	for _, want := range []string{"manifest", "source/main.brs", "components/MainScene.xml", "images/icon_hd.png"} {
		if !names[want] {
			t.Errorf("%s missing from the package", want)
		}
	}
}

func TestRokuOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0", "1.3.1", true}, {"1.2.00001", "1.3.1", true}, {"1.3.00001", "1.3.1", false}, {"1.10.0", "1.9.5", false}} {
		if rokuOlder(c.a, c.b) != c.want {
			t.Errorf("rokuOlder(%q, %q) should be %v", c.a, c.b, c.want)
		}
	}
}

// The example from RFC 2617, section 3.5.
func TestDigestAuth(t *testing.T) {
	got := digestAuth(`Digest realm="testrealm@host.com", qop="auth,auth-int", nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093", opaque="5ccc069c403ebaf9f0171e9517f40e41"`,
		"Mufasa", "Circle Of Life", "GET", "/dir/index.html", "0a4f113b")
	if !strings.Contains(got, `response="6629fae49393a05397450978507c4ef1"`) || !strings.Contains(got, `opaque="5ccc069c403ebaf9f0171e9517f40e41"`) {
		t.Error(got)
	}
}

// fakeRoku answers like a Roku in developer mode.
type fakeRoku struct {
	mu        sync.Mutex
	password  string
	serial    string
	page      string
	installed []byte
	launched  string // query of the last launch
	refuse    int    // status to answer launches with
}

func (f *fakeRoku) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/query/device-info" {
		fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"UTF-8\" ?><device-info><serial-number>%s</serial-number></device-info>", f.serial)
		return
	}
	if r.URL.Path == "/launch/dev" && r.Method == http.MethodPost {
		if f.refuse != 0 {
			w.WriteHeader(f.refuse)
			return
		}
		f.launched = r.URL.Query().Get("server")
		return
	}
	const challenge = `Digest qop="auth", realm="rokudev", nonce="1798651528"`
	auth := r.Header.Get("Authorization")
	cnonce := ""
	for _, m := range digestParam.FindAllStringSubmatch(auth, -1) {
		if m[1] == "cnonce" {
			cnonce = m[2]
		}
	}
	if auth == "" || auth != digestAuth(challenge, "rokudev", f.password, r.Method, r.URL.Path, cnonce) {
		w.Header().Set("WWW-Authenticate", challenge)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodPost {
		file, _, err := r.FormFile("archive")
		if err != nil || r.FormValue("mysubmit") != "Install" {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		f.installed, _ = io.ReadAll(file)
	}
	io.WriteString(w, f.page) //nolint:errcheck
}

func newRokuTest(t *testing.T) (*server, *fakeRoku) {
	t.Helper()
	roku := &fakeRoku{password: "secret", serial: "X1", page: "Install Success."}
	ts := httptest.NewServer(roku)
	t.Cleanup(ts.Close)
	srv := newTestServer(t)
	enableRoku(t, srv)
	srv.restrictLAN = true
	_, port, _ := net.SplitHostPort(ts.Listener.Addr().String())
	srv.rokuUpdate.ecpPort, srv.rokuUpdate.webPort = port, port
	return srv, roku
}

func rokuCall(srv *server, method, path, from string, form url.Values) (int, rokuUpdateStatus) {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "localhost"
	req.RemoteAddr = from + ":5000"
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	var st rokuUpdateStatus
	json.Unmarshal(rec.Body.Bytes(), &st) //nolint:errcheck
	return rec.Code, st
}

func waitForRoku(t *testing.T, srv *server) rokuUpdateStatus {
	t.Helper()
	for range 200 {
		if st := srv.rokuUpdateStatus(context.Background()); !st.Updating {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("update did not finish")
	return rokuUpdateStatus{}
}

func TestRokuUpdate(t *testing.T) {
	const pc = "127.0.0.1" // the stand-in Roku shares it
	srv, roku := newRokuTest(t)
	password := func(p string) int {
		code, _ := rokuCall(srv, http.MethodPost, "/roku/update/password", pc, url.Values{"password": {p}})
		return code
	}

	if code := password("secret"); code != http.StatusBadRequest {
		t.Errorf("password before a Roku was seen: %d", code)
	}
	// A channel from before this feature polls without a version.
	rokuCall(srv, http.MethodGet, "/roku/poll", pc, nil)
	if _, st := rokuCall(srv, http.MethodGet, "/roku/update", pc, nil); !st.Available || st.Ready || st.Address != pc || st.Installed != "0" {
		t.Fatalf("old channel not offered an update: %+v", st)
	}
	if code, _ := rokuCall(srv, http.MethodPost, "/roku/update", pc, nil); code != http.StatusConflict {
		t.Errorf("update without a password: %d", code)
	}
	if code := password("wrong"); code != http.StatusUnprocessableEntity {
		t.Errorf("wrong password: %d", code)
	}
	if code := password("secret"); code != http.StatusOK {
		t.Fatalf("right password: %d", code)
	}

	roku.mu.Lock()
	roku.page = "<font>Install Failure: Compilation Failed.</font>"
	roku.mu.Unlock()
	rokuCall(srv, http.MethodPost, "/roku/update", pc, nil)
	if st := waitForRoku(t, srv); !strings.Contains(st.Error, "Install Failure") || !st.Available {
		t.Errorf("refusal not reported: %+v", st)
	}

	roku.mu.Lock()
	roku.page = "Install Success."
	roku.mu.Unlock()
	if code, st := rokuCall(srv, http.MethodPost, "/roku/update", pc, nil); code != http.StatusAccepted || !st.Updating {
		t.Errorf("start: %d %+v", code, st)
	}
	if st := waitForRoku(t, srv); st.Error != "" || st.Available || st.Installed != st.Latest {
		t.Errorf("after updating: %+v", st)
	}
	want, _ := packageRoku()
	roku.mu.Lock()
	defer roku.mu.Unlock()
	if !bytes.Equal(roku.installed, want) {
		t.Error("the Roku did not get the channel")
	}
}

func TestRokuUpdate_OnlyFromPCOrRoku(t *testing.T) {
	srv, _ := newRokuTest(t)
	ctx := context.Background()
	srv.store.SaveSettings(ctx, map[string]string{"roku_ip": "192.168.1.5", "roku_serial": "X1", "roku_version": "0", "roku_password": "secret"}) //nolint:errcheck

	if code, _ := rokuCall(srv, http.MethodPost, "/roku/update", "192.168.1.9", nil); code != http.StatusForbidden {
		t.Errorf("another device started an update: %d", code)
	}
	if code, _ := rokuCall(srv, http.MethodPost, "/roku/update/password", "192.168.1.5", url.Values{"password": {"x"}}); code != http.StatusForbidden {
		t.Errorf("password set from another device: %d", code)
	}
}

func TestNoteRoku_FollowsSerialNumber(t *testing.T) {
	srv, roku := newRokuTest(t)
	ctx := context.Background()
	srv.store.SaveSettings(ctx, map[string]string{"roku_ip": "192.168.1.5", "roku_serial": "OTHER"}) //nolint:errcheck
	ip := func() string { v, _ := srv.store.GetSetting(ctx, "roku_ip"); return v }

	rokuCall(srv, http.MethodGet, "/roku/poll?version=1.3.00001", "127.0.0.1", nil)
	if ip() != "192.168.1.5" {
		t.Error("a second Roku took over")
	}
	roku.mu.Lock()
	roku.serial = "OTHER"
	roku.mu.Unlock()
	srv.rokuUpdate.lookedUp = nil
	rokuCall(srv, http.MethodGet, "/roku/poll?version=1.3.00001", "127.0.0.1", nil)
	if ip() != "127.0.0.1" {
		t.Error("the Roku was lost when its address changed")
	}
}
