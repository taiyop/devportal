package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newTestLauncherPortal(t *testing.T) (*Portal, string, string) {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "apps.yml")
	runPath := filepath.Join(tmp, "running.yml")
	shortcutsDir := filepath.Join(tmp, "DevPortal Apps")
	appFolder := filepath.Join(tmp, "sample-app")
	if err := os.MkdirAll(appFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	portal := &Portal{
		inner: Inner{
			configPath:  cfgPath,
			runningPath: runPath,
			file: ConfigFile{
				Categories: []CategoryEntry{},
				Apps:       []AppEntry{},
			},
			runtime:  map[string]*Runtime{},
			logs:     map[string][]LogEvent{},
			errors:   map[string]string{},
			favicons: map[string]string{},
		},
		launcherDirOverride:     shortcutsDir,
		launcherAppPathOverride: "/Applications/DevPortal.app",
		launcherSkipLSRegister:  true,
	}
	t.Cleanup(func() {
		portal.StopAll()
	})
	return portal, shortcutsDir, appFolder
}

func makeTestPNGDataURL(t *testing.T, w, h int, c color.NRGBA) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func verifyValidICNS(t *testing.T, data []byte) {
	t.Helper()
	if len(data) < 8 || string(data[:4]) != "icns" {
		t.Fatalf("invalid icns header: len=%d", len(data))
	}
	totalLen := binary.BigEndian.Uint32(data[4:8])
	if int(totalLen) != len(data) {
		t.Fatalf("icns length mismatch: header=%d actual=%d", totalLen, len(data))
	}
	found := map[string]bool{}
	offset := 8
	for offset+8 <= len(data) {
		osType := string(data[offset : offset+4])
		chunkLen := int(binary.BigEndian.Uint32(data[offset+4 : offset+8]))
		if chunkLen < 8 || offset+chunkLen > len(data) {
			t.Fatalf("invalid icns chunk %q len=%d", osType, chunkLen)
		}
		payload := data[offset+8 : offset+chunkLen]
		img, err := png.Decode(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("chunk %q is not valid PNG: %v", osType, err)
		}
		if img.Bounds().Dx() != img.Bounds().Dy() {
			t.Fatalf("chunk %q is not square: %v", osType, img.Bounds())
		}
		found[osType] = true
		offset += chunkLen
	}
	for _, spec := range shortcutICNSChunks {
		if !found[spec.osType] {
			t.Fatalf("missing expected icns chunk %q", spec.osType)
		}
	}
}

func TestLauncherShortcutsLifecycle(t *testing.T) {
	portal, shortcutsDir, appFolder := newTestLauncherPortal(t)

	id1 := "app-notes"
	_, err := portal.Upsert(AppInput{
		ID:       &id1,
		Name:     "Notes & Docs",
		Hostname: "notes",
		Folder:   appFolder,
		Command:  "sleep 60",
	})
	if err != nil {
		t.Fatalf("Upsert app1: %v", err)
	}
	portal.storeFavicon(id1, makeTestPNGDataURL(t, 64, 32, color.NRGBA{R: 59, G: 130, B: 246, A: 255}))

	id2 := "app-svg"
	_, err = portal.Upsert(AppInput{
		ID:       &id2,
		Name:     "SVG Tool's",
		Hostname: "svg-tool",
		Folder:   appFolder,
		Command:  "sleep 60",
	})
	if err != nil {
		t.Fatalf("Upsert app2: %v", err)
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="12" fill="#10b981"/></svg>`
	portal.storeFavicon(id2, "data:image/svg+xml;base64,"+base64.StdEncoding.EncodeToString([]byte(svg)))

	id3 := "app-default-icon"
	_, err = portal.Upsert(AppInput{
		ID:       &id3,
		Name:     "Plain App",
		Hostname: "plain",
		Folder:   appFolder,
		Command:  "sleep 60",
	})
	if err != nil {
		t.Fatalf("Upsert app3: %v", err)
	}

	// Place an unmanaged .app bundle to verify DevPortal never touches it.
	unmanagedPath := filepath.Join(shortcutsDir, "Custom User App.app")
	if err := os.MkdirAll(filepath.Join(unmanagedPath, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unmanagedPath, "Contents", "Info.plist"), []byte("<plist></plist>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Enable shortcuts and verify all 3 apps are created.
	status, err := portal.SetLauncherShortcutsEnabled(true)
	if err != nil {
		t.Fatalf("SetLauncherShortcutsEnabled(true): %v", err)
	}
	if !status.Enabled || status.Count != 3 || status.Error != "" {
		t.Fatalf("unexpected status after enable: %+v", status)
	}

	for _, name := range []string{"Notes & Docs.app", "SVG Tool's.app", "Plain App.app"} {
		bundle := filepath.Join(shortcutsDir, name)
		if !isManagedShortcutBundle(bundle) {
			t.Fatalf("expected managed bundle at %s", bundle)
		}
		plistBytes, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
		if err != nil {
			t.Fatalf("read Info.plist %s: %v", name, err)
		}
		if !strings.Contains(string(plistBytes), "<key>LSUIElement</key>") {
			t.Fatalf("missing LSUIElement in %s", name)
		}
		launcherPath := filepath.Join(bundle, "Contents", "MacOS", "launcher")
		info, err := os.Stat(launcherPath)
		if err != nil {
			t.Fatalf("stat launcher %s: %v", name, err)
		}
		if info.Mode()&0o111 == 0 {
			t.Fatalf("launcher not executable: %s (%v)", name, info.Mode())
		}
		if runtime.GOOS != "windows" {
			if out, err := exec.Command("/bin/sh", "-n", launcherPath).CombinedOutput(); err != nil {
				t.Fatalf("launcher script syntax error in %s: %v\n%s", name, err, string(out))
			}
		}
		icnsBytes, err := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", "app.icns"))
		if err != nil {
			t.Fatalf("read app.icns %s: %v", name, err)
		}
		verifyValidICNS(t, icnsBytes)
	}

	// Verify idempotent sync does not rewrite unchanged bundle.
	notesLauncher := filepath.Join(shortcutsDir, "Notes & Docs.app", "Contents", "MacOS", "launcher")
	oldTime := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(notesLauncher, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if _, err := portal.syncLauncherShortcuts(false); err != nil {
		t.Fatalf("idempotent sync: %v", err)
	}
	afterInfo, err := os.Stat(notesLauncher)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(oldTime) {
		t.Fatalf("expected unchanged bundle to skip rewrite; modTime changed from %v to %v", oldTime, afterInfo.ModTime())
	}

	// Rename app1 -> old .app should be removed and new .app created.
	_, err = portal.Upsert(AppInput{
		ID:       &id1,
		Name:     "Renamed Notes",
		Hostname: "notes",
		Folder:   appFolder,
		Command:  "sleep 60",
	})
	if err != nil {
		t.Fatalf("Upsert rename: %v", err)
	}
	status, err = portal.syncLauncherShortcuts(false)
	if err != nil {
		t.Fatalf("sync after rename: %v", err)
	}
	if status.Count != 3 {
		t.Fatalf("expected 3 managed shortcuts after rename, got %d", status.Count)
	}
	if _, err := os.Stat(filepath.Join(shortcutsDir, "Notes & Docs.app")); !os.IsNotExist(err) {
		t.Fatalf("expected old bundle to be removed after rename")
	}
	if !isManagedShortcutBundle(filepath.Join(shortcutsDir, "Renamed Notes.app")) {
		t.Fatalf("expected new renamed bundle to exist")
	}

	// Delete app3 -> its .app should be removed.
	if err := portal.Delete(id3); err != nil {
		t.Fatalf("Delete app3: %v", err)
	}
	status, err = portal.syncLauncherShortcuts(false)
	if err != nil {
		t.Fatalf("sync after delete: %v", err)
	}
	if status.Count != 2 {
		t.Fatalf("expected 2 managed shortcuts after delete, got %d", status.Count)
	}
	if _, err := os.Stat(filepath.Join(shortcutsDir, "Plain App.app")); !os.IsNotExist(err) {
		t.Fatalf("expected deleted app bundle to be removed")
	}

	// Disable shortcuts -> managed bundles removed, unmanaged bundle preserved!
	status, err = portal.SetLauncherShortcutsEnabled(false)
	if err != nil {
		t.Fatalf("SetLauncherShortcutsEnabled(false): %v", err)
	}
	if status.Enabled || status.Count != 0 {
		t.Fatalf("unexpected status after disable: %+v", status)
	}
	if _, err := os.Stat(filepath.Join(shortcutsDir, "Renamed Notes.app")); !os.IsNotExist(err) {
		t.Fatalf("expected managed bundle removed on disable")
	}
	if _, err := os.Stat(unmanagedPath); err != nil {
		t.Fatalf("expected unmanaged user bundle to be preserved: %v", err)
	}
}

func TestResolveShortcutBundleNamesCollisions(t *testing.T) {
	dir := t.TempDir()
	// Pre-create an unmanaged bundle named "Web.app".
	if err := os.MkdirAll(filepath.Join(dir, "Web.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	apps := []AppEntry{
		{ID: "11111111-aaaa", Name: "Web", Hostname: "web-a"},
		{ID: "22222222-bbbb", Name: "web", Hostname: "web-b"},
		{ID: "33333333-cccc", Name: "API / Admin: v2", Hostname: "api"},
		{ID: "44444444-dddd", Name: "Single", Hostname: "single"},
		{ID: "55555555-eeee", Name: "Web", Hostname: "web"},
	}

	names := resolveShortcutBundleNames(apps, dir)
	seen := map[string]bool{}
	for _, app := range apps {
		got := names[app.ID]
		if !strings.HasSuffix(got, ".app") {
			t.Fatalf("expected .app suffix for %s, got %q", app.ID, got)
		}
		if strings.EqualFold(got, "Web.app") {
			t.Fatalf("must not collide with unmanaged Web.app, got %q for %s", got, app.ID)
		}
		lower := strings.ToLower(got)
		if seen[lower] {
			t.Fatalf("duplicate bundle filename %q", got)
		}
		seen[lower] = true
	}
	if got := names["33333333-cccc"]; got != "API - Admin- v2.app" {
		t.Fatalf("unexpected sanitized name: %q", got)
	}
	if got := names["44444444-dddd"]; got != "Single.app" {
		t.Fatalf("unexpected normal name: %q", got)
	}
}

func TestControlAPIOpenApp(t *testing.T) {
	portal, _, appFolder := newTestLauncherPortal(t)
	if err := portal.listenFirstAvailableControlAPI([]string{"127.0.0.1:0"}); err != nil {
		t.Fatalf("StartControlAPI: %v", err)
	}
	ctrl := portal.ControlAPIStatus()

	id := "open-test-app"
	_, err := portal.Upsert(AppInput{
		ID:       &id,
		Name:     "Open Test",
		Hostname: "open-test",
		Folder:   appFolder,
		Command:  "sleep 60",
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// Pick an ephemeral gateway port so the test never collides with a running port 80 gateway.
	var epPort uint16 = 0
	portal.gatewayMu.Lock()
	err = portal.startGatewayLocked([]string{":0"})
	portal.gatewayMu.Unlock()
	if err != nil {
		t.Fatalf("startGatewayLocked: %v", err)
	}
	epPort = portal.GatewayStatus().Port

	req, err := http.NewRequest(http.MethodPost, ctrl.URL+"/api/v1/apps/"+id+"/open", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ctrl.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /open: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var payload struct {
		URL string  `json:"url"`
		App AppView `json:"app"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	wantPrefix := "http://open-test.devportal.localhost"
	if !strings.HasPrefix(payload.URL, wantPrefix) {
		t.Fatalf("unexpected url %q (want prefix %q, gatewayPort=%d)", payload.URL, wantPrefix, epPort)
	}
	if payload.App.ID != id {
		t.Fatalf("unexpected app id %q", payload.App.ID)
	}

	// Unknown ID returns 404.
	req404, _ := http.NewRequest(http.MethodPost, ctrl.URL+"/api/v1/apps/missing-id/open", nil)
	req404.Header.Set("Authorization", "Bearer "+ctrl.Token)
	resp404, err := http.DefaultClient.Do(req404)
	if err != nil {
		t.Fatalf("POST /open 404: %v", err)
	}
	defer resp404.Body.Close()
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found, got %d", resp404.StatusCode)
	}
}

func TestLauncherBundleMacOSValidationAndScriptExecution(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	portal, shortcutsDir, appFolder := newTestLauncherPortal(t)
	if err := portal.listenFirstAvailableControlAPI([]string{"127.0.0.1:0"}); err != nil {
		t.Fatalf("StartControlAPI: %v", err)
	}
	portal.gatewayMu.Lock()
	err := portal.startGatewayLocked([]string{":0"})
	portal.gatewayMu.Unlock()
	if err != nil {
		t.Fatalf("startGatewayLocked: %v", err)
	}

	id := "e2e-script-app"
	_, err = portal.Upsert(AppInput{
		ID:       &id,
		Name:     "E2E 'Quote' & App",
		Hostname: "e2e-app",
		Folder:   appFolder,
		Command:  "sleep 60",
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	portal.storeFavicon(id, makeTestPNGDataURL(t, 48, 48, color.NRGBA{R: 239, G: 68, B: 68, A: 255}))

	status, err := portal.SetLauncherShortcutsEnabled(true)
	if err != nil {
		t.Fatalf("SetLauncherShortcutsEnabled(true): %v", err)
	}
	if status.Count != 1 {
		t.Fatalf("expected 1 shortcut, got %d", status.Count)
	}

	bundle := filepath.Join(shortcutsDir, "E2E 'Quote' & App.app")
	plistPath := filepath.Join(bundle, "Contents", "Info.plist")
	icnsPath := filepath.Join(bundle, "Contents", "Resources", "app.icns")
	launcherPath := filepath.Join(bundle, "Contents", "MacOS", "launcher")

	if out, err := exec.Command("/usr/bin/plutil", "-lint", plistPath).CombinedOutput(); err != nil {
		t.Fatalf("plutil -lint failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command("/usr/bin/sips", "-g", "pixelWidth", "-g", "pixelHeight", icnsPath).CombinedOutput(); err != nil {
		t.Fatalf("sips failed to parse app.icns: %v\n%s", err, string(out))
	}

	// Execute a copy of the generated launcher script with /usr/bin/open stubbed to capture the URL.
	rawScript, err := os.ReadFile(launcherPath)
	if err != nil {
		t.Fatal(err)
	}
	captureFile := filepath.Join(t.TempDir(), "opened-url.txt")
	stubOpen := filepath.Join(t.TempDir(), "fake-open.sh")
	if err := os.WriteFile(stubOpen, []byte("#!/bin/sh\nprintf '%s' \"$1\" > "+shSingleQuote(captureFile)+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	testScriptPath := filepath.Join(t.TempDir(), "test-launcher.sh")
	patched := strings.ReplaceAll(string(rawScript), `/usr/bin/open "$target_url"`, stubOpen+` "$target_url"`)
	if err := os.WriteFile(testScriptPath, []byte(patched), 0o755); err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("/bin/sh", testScriptPath).CombinedOutput(); err != nil {
		t.Fatalf("launcher script failed: %v\n%s", err, string(out))
	}
	gotURLBytes, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatalf("expected fake-open to capture URL: %v", err)
	}
	gotURL := strings.TrimSpace(string(gotURLBytes))
	wantPrefix := "http://e2e-app.devportal.localhost:"
	if !strings.HasPrefix(gotURL, wantPrefix) {
		t.Fatalf("unexpected opened URL %q (want prefix %q)", gotURL, wantPrefix)
	}
}
