package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGatewayUnknownHost(t *testing.T) {
	p := &Portal{inner: Inner{
		file:    ConfigFile{Apps: []AppEntry{{ID: "1", Hostname: "notes", WakeOnRequest: true}}},
		runtime: map[string]*Runtime{},
		errors:  map[string]string{},
	}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "missing.devportal.localhost"
	p.handleGateway(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code %d body %s", rec.Code, rec.Body.String())
	}
}

func TestGatewayWakesStoppedApp(t *testing.T) {
	dir := t.TempDir()
	p := &Portal{inner: Inner{
		configPath:  filepath.Join(dir, "apps.yml"),
		runningPath: filepath.Join(dir, "running.yml"),
		file: ConfigFile{Apps: []AppEntry{{
			ID:            "1",
			Name:          "notes",
			Hostname:      "notes",
			Folder:        filepath.Join(dir, "missing"),
			Command:       "true",
			WakeOnRequest: false,
		}}},
		runtime: map[string]*Runtime{},
		errors:  map[string]string{},
		logs:    map[string][]LogEvent{},
	}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "notes.devportal.localhost"
	p.handleGateway(rec, req)
	if strings.Contains(rec.Body.String(), "アプリは停止中です") {
		t.Fatal("stopped apps should wake on domain access")
	}
	if rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("code %d body %s", rec.Code, rec.Body.String())
	}
}

func TestGatewayProxiesRunningApp(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "notes.devportal.localhost" {
			t.Errorf("backend host %q", r.Host)
		}
		w.Header().Set("X-From", "backend")
		_, _ = io.WriteString(w, "ok")
	}))
	defer backend.Close()
	u, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	port64, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(port64)
	p := &Portal{inner: Inner{
		file: ConfigFile{Apps: []AppEntry{{ID: "1", Hostname: "notes", WakeOnRequest: true, Port: &port}}},
		runtime: map[string]*Runtime{
			"1": {port: port, ready: true},
		},
		errors: map[string]string{},
	}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/hello", nil)
	req.Host = "notes.devportal.localhost"
	p.handleGateway(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d body %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "ok" {
		t.Fatalf("body %q", rec.Body.String())
	}
	if rec.Header().Get("X-From") != "backend" {
		t.Fatalf("missing backend header")
	}
}

func TestGatewayProxiesIPv6Loopback(t *testing.T) {
	ln, err := net.Listen("tcp", net.JoinHostPort(loopbackV6, "0"))
	if err != nil {
		t.Skip("IPv6 loopback is not available")
	}
	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "notes.devportal.localhost" {
			t.Errorf("backend host %q", r.Host)
		}
		_, _ = io.WriteString(w, "v6ok")
	}))
	backend.Listener = ln
	backend.Start()
	defer backend.Close()
	u, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	port64, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(port64)
	p := &Portal{inner: Inner{
		file: ConfigFile{Apps: []AppEntry{{ID: "1", Hostname: "notes", WakeOnRequest: true, Port: &port}}},
		runtime: map[string]*Runtime{
			"1": {port: port, ready: true, bindHost: loopbackV6},
		},
		errors: map[string]string{},
	}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/hello", nil)
	req.Host = "notes.devportal.localhost"
	p.handleGateway(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d body %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "v6ok" {
		t.Fatalf("body %q", rec.Body.String())
	}
}

func TestGatewayDoesNotListenUntilStarted(t *testing.T) {
	p := newTestPortal()
	st := p.GatewayStatus()
	if st.Running {
		t.Fatal("gateway should not run until started")
	}
	if st.Error != "" {
		t.Fatalf("unexpected error %q", st.Error)
	}
}

func TestGatewayStartStop(t *testing.T) {
	p := newTestPortal()
	addr := freeLocalAddr(t)
	if err := p.listenAndServeGateway(addr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.StopGateway)

	st := p.GatewayStatus()
	if !st.Running {
		t.Fatalf("expected running, status %+v", st)
	}
	if st.Error != "" {
		t.Fatalf("unexpected error %q", st.Error)
	}

	client := &http.Client{Timeout: 2 * time.Second}
	var resp *http.Response
	deadline := time.Now().Add(2 * time.Second)
	for {
		var err error
		resp, err = client.Get(st.Addr + "/")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("code %d", resp.StatusCode)
	}

	if err := p.listenAndServeGateway(addr); err != nil {
		t.Fatalf("second start: %v", err)
	}

	p.StopGateway()
	st = p.GatewayStatus()
	if st.Running {
		t.Fatal("expected stopped")
	}

	deadline = time.Now().Add(2 * time.Second)
	for {
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			_ = ln.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("port still in use after stop: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGatewayStartEmitsStatus(t *testing.T) {
	p := newTestPortal()
	got := make(chan GatewayStatus, 2)
	p.EmitGateway = func(status GatewayStatus) {
		got <- status
	}
	addr := freeLocalAddr(t)
	if err := p.listenAndServeGateway(addr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.StopGateway)

	select {
	case st := <-got:
		if !st.Running {
			t.Fatalf("emit %+v", st)
		}
	case <-time.After(time.Second):
		t.Fatal("no start event")
	}

	p.StopGateway()
	select {
	case st := <-got:
		if st.Running {
			t.Fatalf("stop emit %+v", st)
		}
	case <-time.After(time.Second):
		t.Fatal("no stop event")
	}
}

func TestGatewayFallsBackWhenFirstPortBusy(t *testing.T) {
	hold, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	busy := hold.Addr().String()
	free := freeLocalAddr(t)
	p := newTestPortal()
	if err := p.listenFirstAvailable([]string{busy, free}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.StopGateway)
	st := p.GatewayStatus()
	if !st.Running {
		t.Fatalf("status %+v", st)
	}
	_, want, err := net.SplitHostPort(free)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%d", st.Port) != want {
		t.Fatalf("port %d want %s status %+v", st.Port, want, st)
	}
}

func TestStartGatewaySkipsPort80WithoutFailing(t *testing.T) {
	port80BusyBefore := isOpen(80)
	if !port80BusyBefore && runtime.GOOS == "darwin" {
		if ln, err := net.Listen("tcp4", "0.0.0.0:80"); err != nil {
			port80BusyBefore = true
		} else {
			_ = ln.Close()
		}
	}
	p := newTestPortal()
	if err := p.StartGateway(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.StopGateway)
	st := p.GatewayStatus()
	if !st.Running || st.Error != "" {
		t.Fatalf("status %+v", st)
	}
	if st.Port == 0 {
		t.Fatal("missing port")
	}
	if runtime.GOOS == "darwin" && !port80BusyBefore && st.Port != 80 {
		t.Fatalf("expected port 80 on macOS when free, got %+v", st)
	}
	if st.Port == 80 && st.Note != "" {
		t.Fatalf("unexpected note on port 80: %q", st.Note)
	}
	if st.Port != 80 && (st.Note == "" || !strings.Contains(st.Note, fmt.Sprintf("%d", st.Port))) {
		t.Fatalf("expected fallback note, got %+v", st)
	}
	if st.Port != 80 {
		return
	}
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest(http.MethodGet, "http://notes.devportal.localhost/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hostname via :80 code %d", resp.StatusCode)
	}
}

func TestPreferredGatewayPortIs80(t *testing.T) {
	addrs := listenAddrsFor(0)
	if addrs[0] != ":80" {
		t.Fatalf("preferred %q", addrs[0])
	}
	if addrs[len(addrs)-1] != ":0" {
		t.Fatalf("auto fallback %q", addrs[len(addrs)-1])
	}
	if listenPortOf(":80") != 80 || listenPortOf(":7341") != 7341 {
		t.Fatal("port parse")
	}
}

func TestListenAddrsForUsesConfiguredPortFirst(t *testing.T) {
	addrs := listenAddrsFor(8080)
	if addrs[0] != ":8080" {
		t.Fatalf("preferred %q", addrs[0])
	}
	seen80 := false
	for _, addr := range addrs[1:] {
		if addr == ":8080" {
			t.Fatalf("duplicate %v", addrs)
		}
		if addr == ":80" {
			seen80 = true
		}
	}
	if !seen80 {
		t.Fatalf("expected :80 fallback, got %v", addrs)
	}
}

func TestSetGatewayPortPersistsAndListens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "apps.yml")
	p := newTestPortal()
	p.inner.configPath = path
	if err := saveConfig(path, ConfigFile{}); err != nil {
		t.Fatal(err)
	}

	hold, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(hold.Addr().(*net.TCPAddr).Port)
	if err := hold.Close(); err != nil {
		t.Fatal(err)
	}

	if err := p.SetGatewayPort(port); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if preferredGatewayPort(loaded) != port {
		t.Fatalf("saved %+v", loaded.GatewayPort)
	}

	if err := p.StartGateway(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.StopGateway)
	st := p.GatewayStatus()
	if !st.Running || st.PreferredPort != port {
		t.Fatalf("status %+v", st)
	}
	if st.Port != port && (st.Note == "" || !strings.Contains(st.Note, fmt.Sprintf("%d", port))) {
		t.Fatalf("expected fallback note, got %+v", st)
	}
}

func TestSetGatewayPortEmptyIs80(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "apps.yml")
	p := newTestPortal()
	p.inner.configPath = path
	if err := saveConfig(path, ConfigFile{}); err != nil {
		t.Fatal(err)
	}
	if err := p.SetGatewayPort(0); err != nil {
		t.Fatal(err)
	}
	st := p.GatewayStatus()
	if st.PreferredPort != 80 {
		t.Fatalf("status %+v", st)
	}
}

func TestGatewayStatusPreferredPortWhenStopped(t *testing.T) {
	p := newTestPortal()
	port := uint16(8888)
	p.inner.file.GatewayPort = &port
	st := p.GatewayStatus()
	if st.Running {
		t.Fatal("expected stopped")
	}
	if st.PreferredPort != 8888 || st.Port != 8888 {
		t.Fatalf("status %+v", st)
	}
}

func TestGatewayAcceptsIPv4AndIPv6(t *testing.T) {
	p := newTestPortal()
	if err := p.listenAndServeGateway(":0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.StopGateway)
	st := p.GatewayStatus()
	if !st.Running {
		t.Fatalf("status %+v", st)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	for _, raw := range []string{
		fmt.Sprintf("http://127.0.0.1:%d/", st.Port),
		fmt.Sprintf("http://[%s]:%d/", net.IPv6loopback.String(), st.Port),
	} {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "notes.devportal.localhost"
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s code %d", raw, resp.StatusCode)
		}
	}
}

func TestAllowsLoopbackConn(t *testing.T) {
	tcp := func(ip string, port int) net.Addr {
		return &net.TCPAddr{IP: net.ParseIP(ip), Port: port}
	}
	for _, tc := range []struct {
		local, remote net.Addr
		want          bool
	}{
		{tcp("127.0.0.1", 80), tcp("127.0.0.1", 50000), true},
		{tcp("::1", 80), tcp("::1", 50000), true},
		{tcp("::ffff:127.0.0.1", 80), tcp("::ffff:127.0.0.1", 50000), true},
		{tcp("127.0.0.1", 80), tcp("192.168.1.20", 50000), false},
		{tcp("192.168.1.10", 80), tcp("192.168.1.10", 50000), false},
		{tcp("192.168.1.10", 80), tcp("192.168.1.20", 50000), false},
		{tcp("100.90.10.1", 80), tcp("100.90.10.2", 50000), false},
		{tcp("fd7a:115c:a1e0::1", 80), tcp("fd7a:115c:a1e0::2", 50000), false},
	} {
		if got := allowsLoopbackConn(tc.local, tc.remote); got != tc.want {
			t.Fatalf("allowsLoopbackConn(%v, %v) = %t, want %t", tc.local, tc.remote, got, tc.want)
		}
	}
}

func TestLoopbackOnlyListenerRejectsNonLoopbackAndLANHostnames(t *testing.T) {
	rawLn, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := tcpListenPort(rawLn)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()
	backendPort := tcpListenPort(backend.Listener)

	p := newTestPortal()
	p.inner.file.Apps = []AppEntry{{ID: "notes", Hostname: "notes", Port: &backendPort}}
	p.inner.runtime["notes"] = &Runtime{port: backendPort, ready: true}
	p.gatewayMu.Lock()
	p.serveGatewayLocked([]net.Listener{loopbackOnlyListener{Listener: rawLn}}, port, "")
	p.syncInnerGatewayPort(port)
	p.gatewayMu.Unlock()
	t.Cleanup(p.StopGateway)

	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()

	loopbackReq, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	loopbackReq.Host = "notes.devportal.localhost"
	resp, err := client.Do(loopbackReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("loopback status %d", resp.StatusCode)
	}

	lanHostReq, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	lanHostReq.Host = "notes.devportal.home.arpa"
	lanHostResp, err := client.Do(lanHostReq)
	if err != nil {
		t.Fatal(err)
	}
	lanHostResp.Body.Close()
	if lanHostResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for LAN hostname, got %d", lanHostResp.StatusCode)
	}

	nonLoopbackIP := firstNonLoopbackIPv4(t)
	if nonLoopbackIP == "" {
		return
	}
	extReq, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s:%d/", nonLoopbackIP, port), nil)
	if err != nil {
		t.Fatal(err)
	}
	extReq.Host = "notes.devportal.localhost"
	if extResp, err := client.Do(extReq); err == nil {
		extResp.Body.Close()
		t.Fatalf("expected non-loopback connection to %s to be rejected, got status %d", nonLoopbackIP, extResp.StatusCode)
	}
}

func firstNonLoopbackIPv4(t *testing.T) string {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 != nil && !ip4.IsLoopback() && !ip4.IsUnspecified() {
				return ip4.String()
			}
		}
	}
	return ""
}

func TestPrepareHostnameURLStartsGateway(t *testing.T) {
	p := newTestPortal()
	t.Cleanup(p.StopGateway)
	got, err := p.PrepareHostnameURL("http://notes.devportal.localhost/path")
	if err != nil {
		t.Fatal(err)
	}
	st := p.GatewayStatus()
	if !st.Running {
		t.Fatal("gateway should start")
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Hostname() != "notes.devportal.localhost" {
		t.Fatalf("host %q", u.Hostname())
	}
	if st.Port != 80 && u.Port() != fmt.Sprintf("%d", st.Port) {
		t.Fatalf("url %q status %+v", got, st)
	}
}

func newTestPortal() *Portal {
	return &Portal{inner: Inner{
		file:    ConfigFile{},
		runtime: map[string]*Runtime{},
		errors:  map[string]string{},
	}}
}

func (p *Portal) listenAndServeGateway(addr string) error {
	return p.listenFirstAvailable([]string{addr})
}

func (p *Portal) listenFirstAvailable(addrs []string) error {
	p.gatewayMu.Lock()
	err := p.startGatewayLocked(addrs)
	p.gatewayMu.Unlock()
	p.emitGateway()
	p.emitAllViews()
	return err
}

func freeLocalAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}
