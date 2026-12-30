package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServerModeEndpoint(t *testing.T) {
	srv := newTestServer(t)
	stopped := 0
	srv.sharing.advertise = func() func() { return func() { stopped++ } }
	srv.loadServerMode(context.Background())
	if !srv.sharing.on() {
		t.Fatal("server mode should start on")
	}
	if got := do(srv, "POST", "/server-mode?on=false", fromRoku, nil).Code; got != http.StatusForbidden {
		t.Errorf("another device switched it off: %d", got)
	}
	if got := do(srv, "POST", "/server-mode?on=maybe", fromPC, nil).Code; got != http.StatusBadRequest {
		t.Errorf("bad value: %d", got)
	}
	if rec := do(srv, "POST", "/server-mode?on=false", fromPC, nil); rec.Code != 200 || srv.sharing.on() || stopped != 1 {
		t.Errorf("switching off: status %d, on=%v, stopped=%d", rec.Code, srv.sharing.on(), stopped)
	}
	srv.sharing.set(true)
	srv.loadServerMode(context.Background()) // as after a restart
	if srv.sharing.on() {
		t.Error("choice not remembered")
	}
	do(srv, "POST", "/server-mode?on=true", fromPC, nil)
	if !srv.sharing.on() {
		t.Error("could not switch back on")
	}
}

// lanIP returns an address of this machine that isn't loopback; connecting to
// it looks to the server like another device.
func lanIP(t *testing.T) string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	t.Skip("no network")
	return ""
}

func TestServerModeOffCutsOtherDevices(t *testing.T) {
	ip := lanIP(t)
	var sh sharing
	ln, err := net.Listen("tcp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	hs := &http.Server{ConnState: sh.connState, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello\n") //nolint:errcheck
		if r.URL.Path == "/stream" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	})}
	go hs.Serve(ln) //nolint:errcheck
	defer hs.Close()

	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	get := func(host string) error {
		res, err := client.Get("http://" + net.JoinHostPort(host, port) + "/")
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	if err := get(ip); err != nil {
		t.Fatalf("server mode on: %v", err)
	}

	res, err := client.Get("http://" + net.JoinHostPort(ip, port) + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body := bufio.NewReader(res.Body)
	body.ReadString('\n') //nolint:errcheck
	began := time.Now()
	sh.set(false)
	if _, err := body.ReadByte(); err == nil || time.Since(began) > 5*time.Second {
		t.Errorf("stream kept going: err=%v after %v", err, time.Since(began))
	}
	if get(ip) == nil {
		t.Error("another device connected with server mode off")
	}
	if err := get("127.0.0.1"); err != nil {
		t.Errorf("this computer was locked out: %v", err)
	}
	sh.set(true)
	if err := get(ip); err != nil {
		t.Errorf("not reachable after switching back on: %v", err)
	}
}
