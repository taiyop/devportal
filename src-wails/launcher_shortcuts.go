package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
)

const (
	launcherShortcutsFolderName = "DevPortal Apps"
	launcherScriptVersion       = "1"
	lsRegisterPath              = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
)

type icnsChunkSpec struct {
	osType string
	size   int
}

var shortcutICNSChunks = []icnsChunkSpec{
	{osType: "icp5", size: 32},
	{osType: "icp6", size: 64},
	{osType: "ic07", size: 128},
	{osType: "ic08", size: 256},
	{osType: "ic09", size: 512},
}

func defaultLauncherShortcutsDir() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, "Applications", launcherShortcutsFolderName)
}

func detectDevPortalAppPath() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
			exe = resolved
		}
		dir := filepath.Dir(exe)
		for {
			base := filepath.Base(dir)
			lower := strings.ToLower(base)
			if strings.HasSuffix(lower, ".app") && !strings.HasSuffix(lower, ".dev.app") {
				return dir
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	const systemApp = "/Applications/DevPortal.app"
	if info, err := os.Stat(systemApp); err == nil && info.IsDir() {
		return systemApp
	}
	return ""
}

func (p *Portal) launcherShortcutsSupported() bool {
	return runtime.GOOS == "darwin" || strings.TrimSpace(p.launcherDirOverride) != ""
}

func (p *Portal) launcherShortcutsDir() string {
	if strings.TrimSpace(p.launcherDirOverride) != "" {
		return p.launcherDirOverride
	}
	return defaultLauncherShortcutsDir()
}

func (p *Portal) launcherDevPortalAppPath() string {
	if strings.TrimSpace(p.launcherAppPathOverride) != "" {
		return p.launcherAppPathOverride
	}
	return detectDevPortalAppPath()
}

func (p *Portal) LauncherShortcutsStatus() LauncherShortcutsStatus {
	supported := p.launcherShortcutsSupported()
	dir := p.launcherShortcutsDir()

	inner := p.lock()
	enabled := inner.file.LauncherShortcuts.Enabled
	p.unlock()

	p.launcherMu.Lock()
	lastErr := p.launcherErr
	p.launcherMu.Unlock()

	count := 0
	if supported && enabled && dir != "" {
		count = countManagedShortcuts(dir)
	}
	return LauncherShortcutsStatus{
		Supported: supported,
		Enabled:   enabled,
		Dir:       dir,
		Count:     count,
		Error:     lastErr,
	}
}

func (p *Portal) emitLauncherShortcuts() {
	if p.EmitLauncherShortcuts != nil {
		p.EmitLauncherShortcuts(p.LauncherShortcutsStatus())
	}
}

func (p *Portal) SetLauncherShortcutsEnabled(enabled bool) (LauncherShortcutsStatus, error) {
	if enabled && !p.launcherShortcutsSupported() {
		return p.LauncherShortcutsStatus(), errString("ランチャー連携は macOS でのみ利用できます")
	}

	inner := p.lock()
	next := inner.file
	next.LauncherShortcuts.Enabled = enabled
	if err := saveConfig(inner.configPath, next); err != nil {
		p.unlock()
		return p.LauncherShortcutsStatus(), err
	}
	inner.file = next
	p.unlock()

	if enabled {
		return p.syncLauncherShortcuts(false)
	}
	return p.clearLauncherShortcuts()
}

func (p *Portal) SyncLauncherShortcuts() (LauncherShortcutsStatus, error) {
	return p.syncLauncherShortcuts(true)
}

func (p *Portal) syncLauncherShortcutsAsync() {
	if !p.launcherShortcutsSupported() {
		return
	}
	inner := p.lock()
	enabled := inner.file.LauncherShortcuts.Enabled
	p.unlock()
	if !enabled {
		return
	}
	go func() {
		_, _ = p.syncLauncherShortcuts(false)
	}()
}

func (p *Portal) OpenLauncherShortcutsDir() error {
	if !p.launcherShortcutsSupported() {
		return errString("ランチャー連携は macOS でのみ利用できます")
	}
	dir := p.launcherShortcutsDir()
	if dir == "" {
		return errString("ショートカット保存先を解決できませんでした")
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		inner := p.lock()
		enabled := inner.file.LauncherShortcuts.Enabled
		p.unlock()
		if enabled {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("フォルダを作成できませんでした: %w", err)
			}
		} else {
			dir = filepath.Dir(dir)
		}
	}
	return openInFileManager(dir)
}

func (p *Portal) clearLauncherShortcuts() (LauncherShortcutsStatus, error) {
	p.launcherMu.Lock()
	dir := p.launcherShortcutsDir()
	var removeErr error
	if dir != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
					continue
				}
				bundlePath := filepath.Join(dir, entry.Name())
				if !isManagedShortcutBundle(bundlePath) {
					continue
				}
				if err := os.RemoveAll(bundlePath); err != nil && removeErr == nil {
					removeErr = fmt.Errorf("ショートカットを削除できませんでした: %w", err)
				}
			}
			// Remove the folder only if it is now completely empty.
			_ = os.Remove(dir)
		} else if !os.IsNotExist(err) {
			removeErr = fmt.Errorf("ショートカットフォルダを読めませんでした: %w", err)
		}
	}
	if removeErr != nil {
		p.launcherErr = removeErr.Error()
	} else {
		p.launcherErr = ""
	}
	p.launcherMu.Unlock()

	p.emitLauncherShortcuts()
	return p.LauncherShortcutsStatus(), removeErr
}

func (p *Portal) syncLauncherShortcuts(force bool) (LauncherShortcutsStatus, error) {
	if !p.launcherShortcutsSupported() {
		return p.LauncherShortcutsStatus(), nil
	}

	p.launcherMu.Lock()
	defer func() {
		p.emitLauncherShortcuts()
	}()

	inner := p.lock()
	enabled := inner.file.LauncherShortcuts.Enabled
	cfgPath := inner.configPath
	apps := make([]AppEntry, len(inner.file.Apps))
	copy(apps, inner.file.Apps)
	favicons := make(map[string]string, len(inner.favicons))
	for k, v := range inner.favicons {
		favicons[k] = v
	}
	p.unlock()

	if !enabled {
		p.launcherErr = ""
		p.launcherMu.Unlock()
		return p.LauncherShortcutsStatus(), nil
	}

	dir := p.launcherShortcutsDir()
	if dir == "" {
		err := errString("ショートカット保存先を解決できませんでした")
		p.launcherErr = err.Error()
		p.launcherMu.Unlock()
		return p.LauncherShortcutsStatus(), err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		wrapped := fmt.Errorf("ショートカットフォルダを作成できませんでした: %w", err)
		p.launcherErr = wrapped.Error()
		p.launcherMu.Unlock()
		return p.LauncherShortcutsStatus(), wrapped
	}

	apiJSONPath := apiInfoPathForConfig(cfgPath)
	devPortalAppPath := p.launcherDevPortalAppPath()
	bundleNames := resolveShortcutBundleNames(apps, dir)

	desiredLower := make(map[string]struct{}, len(apps))
	var firstErr error
	var updatedPaths []string

	for _, app := range apps {
		fileName := bundleNames[app.ID]
		desiredLower[strings.ToLower(fileName)] = struct{}{}
		targetPath := filepath.Join(dir, fileName)

		favicon := favicons[app.ID]
		syncHash := computeShortcutSyncHash(app, favicon, apiJSONPath, devPortalAppPath)

		if !force && isShortcutBundleUpToDate(targetPath, syncHash) {
			continue
		}

		if err := writeShortcutBundle(dir, targetPath, app, favicon, apiJSONPath, devPortalAppPath, syncHash); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		updatedPaths = append(updatedPaths, targetPath)
	}

	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
				continue
			}
			if _, keep := desiredLower[strings.ToLower(entry.Name())]; keep {
				continue
			}
			stalePath := filepath.Join(dir, entry.Name())
			if !isManagedShortcutBundle(stalePath) {
				continue
			}
			if err := os.RemoveAll(stalePath); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("不要なショートカットを削除できませんでした: %w", err)
			}
		}
	}

	skipLS := p.launcherSkipLSRegister
	if firstErr != nil {
		p.launcherErr = firstErr.Error()
	} else {
		p.launcherErr = ""
	}
	p.launcherMu.Unlock()

	if !skipLS && runtime.GOOS == "darwin" {
		for _, bundlePath := range updatedPaths {
			registerShortcutWithLaunchServices(bundlePath)
		}
	}

	return p.LauncherShortcutsStatus(), firstErr
}

func resolveShortcutBundleNames(apps []AppEntry, dir string) map[string]string {
	rawBase := make(map[string]string, len(apps))
	counts := make(map[string]int, len(apps))
	for _, app := range apps {
		base := sanitizeShortcutBaseName(app.Name)
		if base == "" {
			base = sanitizeShortcutBaseName(app.Hostname)
		}
		if base == "" {
			base = sanitizeShortcutBaseName(app.ID)
		}
		if base == "" {
			base = "DevPortal App"
		}
		rawBase[app.ID] = base
		counts[strings.ToLower(base)]++
	}

	used := make(map[string]struct{}, len(apps))
	out := make(map[string]string, len(apps))

	for _, app := range apps {
		base := rawBase[app.ID]
		candidate := base
		if counts[strings.ToLower(base)] > 1 {
			if host := sanitizeShortcutBaseName(app.Hostname); host != "" && !strings.EqualFold(host, base) {
				candidate = fmt.Sprintf("%s (%s)", base, host)
			}
		}

		// Ensure unique case-insensitive filename and avoid clobbering any unmanaged .app in dir.
		chosen := candidate
		for attempt := 0; ; attempt++ {
			fileName := chosen + ".app"
			lower := strings.ToLower(fileName)
			_, taken := used[lower]
			blockedByUnmanaged := false
			if !taken && dir != "" {
				existingPath := filepath.Join(dir, fileName)
				if info, err := os.Stat(existingPath); err == nil && info.IsDir() && !isManagedShortcutBundle(existingPath) {
					blockedByUnmanaged = true
				}
			}
			if !taken && !blockedByUnmanaged {
				used[lower] = struct{}{}
				out[app.ID] = fileName
				break
			}
			shortID := shortShortcutIDSuffix(app.ID)
			switch attempt {
			case 0:
				if blockedByUnmanaged {
					chosen = fmt.Sprintf("%s (DevPortal)", candidate)
				} else {
					chosen = fmt.Sprintf("%s (%s)", base, shortID)
				}
			default:
				chosen = fmt.Sprintf("%s (%s-%d)", base, shortID, attempt+1)
			}
		}
	}

	return out
}

func sanitizeShortcutBaseName(raw string) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r == '/' || r == '\\' || r == ':':
			if b.Len() > 0 {
				b.WriteByte('-')
				lastSpace = false
			}
		case unicode.IsControl(r):
			continue
		case unicode.IsSpace(r):
			if b.Len() > 0 && !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		default:
			b.WriteRune(r)
			lastSpace = false
		}
	}
	s := strings.TrimSpace(b.String())
	s = strings.TrimLeft(s, ".")
	s = strings.TrimSpace(s)
	if strings.HasSuffix(strings.ToLower(s), ".app") {
		s = strings.TrimSpace(s[:len(s)-4])
	}
	if len(s) > 80 {
		s = strings.TrimSpace(s[:80])
	}
	return s
}

func shortShortcutIDSuffix(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			if b.Len() >= 8 {
				break
			}
		}
	}
	if b.Len() > 0 {
		return b.String()
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:4])
}

func safeBundleIdentifierSegment(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		sum := sha256.Sum256([]byte(id))
		return hex.EncodeToString(sum[:8])
	}
	return out
}

func computeShortcutSyncHash(app AppEntry, favicon, apiJSONPath, devPortalAppPath string) string {
	h := sha256.New()
	parts := []string{
		"v=" + launcherScriptVersion,
		"id=" + app.ID,
		"name=" + app.Name,
		"desc=" + app.Description,
		"host=" + app.Hostname,
		"api=" + apiJSONPath,
		"app=" + devPortalAppPath,
		"favicon=" + favicon,
	}
	for _, part := range parts {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	if favicon == "" {
		_, _ = h.Write(appIcon)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func countManagedShortcuts(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
			continue
		}
		if isManagedShortcutBundle(filepath.Join(dir, entry.Name())) {
			count++
		}
	}
	return count
}

func isManagedShortcutBundle(bundlePath string) bool {
	raw, err := os.ReadFile(filepath.Join(bundlePath, "Contents", "Info.plist"))
	if err != nil {
		return false
	}
	text := string(raw)
	return strings.Contains(text, "<key>DevPortalManaged</key>") && strings.Contains(text, "<true/>")
}

func isShortcutBundleUpToDate(bundlePath, expectedHash string) bool {
	raw, err := os.ReadFile(filepath.Join(bundlePath, "Contents", "Info.plist"))
	if err != nil {
		return false
	}
	text := string(raw)
	if !strings.Contains(text, "<key>DevPortalManaged</key>") {
		return false
	}
	if !strings.Contains(text, "<string>"+expectedHash+"</string>") {
		return false
	}
	if _, err := os.Stat(filepath.Join(bundlePath, "Contents", "MacOS", "launcher")); err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(bundlePath, "Contents", "Resources", "app.icns")); err != nil {
		return false
	}
	return true
}

func writeShortcutBundle(dir, targetPath string, app AppEntry, favicon, apiJSONPath, devPortalAppPath, syncHash string) error {
	tmpDir, err := os.MkdirTemp(dir, ".devportal-shortcut-*.tmp")
	if err != nil {
		return fmt.Errorf("一時ディレクトリを作成できませんでした: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	contentsDir := filepath.Join(tmpDir, "Contents")
	macOSDir := filepath.Join(contentsDir, "MacOS")
	resDir := filepath.Join(contentsDir, "Resources")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		return fmt.Errorf("ショートカット構造を作成できませんでした: %w", err)
	}
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		return fmt.Errorf("ショートカットリソースフォルダを作成できませんでした: %w", err)
	}

	plistContent := renderShortcutInfoPlist(app, syncHash)
	if err := os.WriteFile(filepath.Join(contentsDir, "Info.plist"), []byte(plistContent), 0o644); err != nil {
		return fmt.Errorf("Info.plist を書き出せませんでした: %w", err)
	}

	scriptContent := renderLauncherScript(app, apiJSONPath, devPortalAppPath)
	launcherPath := filepath.Join(macOSDir, "launcher")
	if err := os.WriteFile(launcherPath, []byte(scriptContent), 0o755); err != nil {
		return fmt.Errorf("起動スクリプトを書き出せませんでした: %w", err)
	}
	if err := os.Chmod(launcherPath, 0o755); err != nil {
		return fmt.Errorf("起動スクリプトに実行権限を付与できませんでした: %w", err)
	}

	icnsData, err := buildShortcutICNS(favicon)
	if err != nil {
		return fmt.Errorf("アイコンを生成できませんでした: %w", err)
	}
	if err := os.WriteFile(filepath.Join(resDir, "app.icns"), icnsData, 0o644); err != nil {
		return fmt.Errorf("アイコンを書き出せませんでした: %w", err)
	}

	if err := os.Chmod(tmpDir, 0o755); err != nil {
		return fmt.Errorf("ショートカットの権限を設定できませんでした: %w", err)
	}

	if _, err := os.Stat(targetPath); err == nil {
		if !isManagedShortcutBundle(targetPath) {
			return errString("既存のアプリと名前が衝突しました: " + filepath.Base(targetPath))
		}
		if err := os.RemoveAll(targetPath); err != nil {
			return fmt.Errorf("古いショートカットを更新できませんでした: %w", err)
		}
	}

	if err := os.Rename(tmpDir, targetPath); err != nil {
		return fmt.Errorf("ショートカットを配置できませんでした: %w", err)
	}
	now := time.Now()
	_ = os.Chtimes(targetPath, now, now)
	return nil
}

func escapeXMLText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func renderShortcutInfoPlist(app AppEntry, syncHash string) string {
	displayName := strings.TrimSpace(app.Name)
	if displayName == "" {
		displayName = app.Hostname
	}
	if displayName == "" {
		displayName = app.ID
	}
	infoParts := []string{"DevPortal"}
	if app.Hostname != "" {
		infoParts = append(infoParts, fullHostname(app.Hostname))
	}
	if strings.TrimSpace(app.Description) != "" {
		infoParts = append(infoParts, strings.TrimSpace(app.Description))
	}
	infoString := strings.Join(infoParts, " - ")
	bundleID := "devportal.shortcut." + safeBundleIdentifierSegment(app.ID)

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>ja</string>
	<key>CFBundleDisplayName</key>
	<string>%s</string>
	<key>CFBundleExecutable</key>
	<string>launcher</string>
	<key>CFBundleGetInfoString</key>
	<string>%s</string>
	<key>CFBundleIconFile</key>
	<string>app.icns</string>
	<key>CFBundleIdentifier</key>
	<string>%s</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>%s</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>1.0</string>
	<key>CFBundleVersion</key>
	<string>1</string>
	<key>DevPortalAppID</key>
	<string>%s</string>
	<key>DevPortalManaged</key>
	<true/>
	<key>DevPortalSyncHash</key>
	<string>%s</string>
	<key>LSMinimumSystemVersion</key>
	<string>13.0</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
`,
		escapeXMLText(displayName),
		escapeXMLText(infoString),
		escapeXMLText(bundleID),
		escapeXMLText(displayName),
		escapeXMLText(app.ID),
		escapeXMLText(syncHash),
	)
}

func renderLauncherScript(app AppEntry, apiJSONPath, devPortalAppPath string) string {
	displayName := strings.TrimSpace(app.Name)
	if displayName == "" {
		displayName = app.ID
	}
	escapedIDPath := url.PathEscape(app.ID)

	return fmt.Sprintf(`#!/bin/sh
set -u

APP_ID_PATH=%s
APP_NAME=%s
API_JSON=%s
DEVPORTAL_APP=%s

read_json_field() {
  /usr/bin/plutil -extract "$2" raw -o - "$1" 2>/dev/null
}

notify_error() {
  /usr/bin/osascript - "$APP_NAME" "$1" <<'APPLESCRIPT' >/dev/null 2>&1
on run argv
  display alert (item 1 of argv) message (item 2 of argv) as warning
end run
APPLESCRIPT
}

try_open_via_api() {
  [ -r "$API_JSON" ] || return 2
  api_url=$(read_json_field "$API_JSON" url)
  api_token=$(read_json_field "$API_JSON" token)
  [ -n "$api_url" ] && [ -n "$api_token" ] || return 2

  tmp_resp=$(/usr/bin/mktemp "${TMPDIR:-/tmp}/devportal-open.XXXXXX") || return 1
  http_code=$(printf 'header = "Authorization: Bearer %%s"\n' "$api_token" | \
    /usr/bin/curl -sS -m 25 -K - -o "$tmp_resp" -w '%%{http_code}' \
      -X POST \
      -H "Content-Type: application/json" \
      "$api_url/api/v1/apps/$APP_ID_PATH/open" 2>/dev/null)
  curl_rc=$?

  if [ "$curl_rc" -ne 0 ] || [ "$http_code" = "000" ]; then
    /bin/rm -f "$tmp_resp"
    return 2
  fi

  if [ "$http_code" -ge 200 ] && [ "$http_code" -lt 300 ]; then
    target_url=$(read_json_field "$tmp_resp" url)
    /bin/rm -f "$tmp_resp"
    case "$target_url" in
      http://*|https://*)
        /usr/bin/open "$target_url"
        return 0
        ;;
    esac
    notify_error "開く URL を取得できませんでした。"
    return 1
  fi

  err_msg=$(read_json_field "$tmp_resp" error)
  /bin/rm -f "$tmp_resp"
  [ -n "$err_msg" ] || err_msg="アプリを開けませんでした (HTTP $http_code)。"
  notify_error "$err_msg"
  return 1
}

try_open_via_api
rc=$?
if [ "$rc" -eq 0 ] || [ "$rc" -eq 1 ]; then
  exit "$rc"
fi

if [ -n "$DEVPORTAL_APP" ] && [ -d "$DEVPORTAL_APP" ]; then
  /usr/bin/open -g -a "$DEVPORTAL_APP" >/dev/null 2>&1 || true
elif [ -d "/Applications/DevPortal.app" ]; then
  /usr/bin/open -g -a "/Applications/DevPortal.app" >/dev/null 2>&1 || true
else
  /usr/bin/open -g -b "devportal" >/dev/null 2>&1 || true
fi

i=0
while [ "$i" -lt 75 ]; do
  /bin/sleep 0.2
  try_open_via_api
  rc=$?
  if [ "$rc" -eq 0 ] || [ "$rc" -eq 1 ]; then
    exit "$rc"
  fi
  i=$((i + 1))
done

notify_error "DevPortal を起動できませんでした。DevPortal がインストールされているか確認してください。"
exit 1
`,
		shSingleQuote(escapedIDPath),
		shSingleQuote(displayName),
		shSingleQuote(apiJSONPath),
		shSingleQuote(devPortalAppPath),
	)
}

func registerShortcutWithLaunchServices(bundlePath string) {
	if runtime.GOOS != "darwin" {
		return
	}
	if _, err := os.Stat(lsRegisterPath); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, lsRegisterPath, "-f", bundlePath).Run()
}

func buildShortcutICNS(faviconDataURL string) ([]byte, error) {
	img, isFallback := decodeShortcutIconImage(faviconDataURL)
	if img == nil {
		return nil, errString("アイコン画像を読み込めませんでした")
	}

	var chunks bytes.Buffer
	for _, spec := range shortcutICNSChunks {
		rendered := renderSquareIconCanvas(img, spec.size, !isFallback)
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, rendered); err != nil {
			return nil, err
		}
		pngBytes := pngBuf.Bytes()
		chunks.WriteString(spec.osType)
		_ = binary.Write(&chunks, binary.BigEndian, uint32(8+len(pngBytes)))
		chunks.Write(pngBytes)
	}

	var out bytes.Buffer
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, uint32(8+chunks.Len()))
	out.Write(chunks.Bytes())
	return out.Bytes(), nil
}

func decodeShortcutIconImage(faviconDataURL string) (image.Image, bool) {
	if mime, raw, ok := decodeFaviconDataURL(faviconDataURL); ok {
		if img := decodeImageBytes(mime, raw); img != nil {
			return img, false
		}
	}
	if len(appIcon) > 0 {
		if img, _, err := image.Decode(bytes.NewReader(appIcon)); err == nil && img != nil {
			return img, true
		}
	}
	// Ultimate programmatic fallback (solid rounded accent square) if appIcon is unavailable.
	fallback := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			fallback.SetNRGBA(x, y, color.NRGBA{R: 24, G: 24, B: 27, A: 255})
		}
	}
	return fallback, true
}

func decodeFaviconDataURL(dataURL string) (string, []byte, bool) {
	s := strings.TrimSpace(dataURL)
	if !strings.HasPrefix(strings.ToLower(s), "data:") {
		return "", nil, false
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return "", nil, false
	}
	meta := strings.TrimPrefix(strings.ToLower(s[:comma]), "data:")
	parts := strings.Split(meta, ";")
	mime := strings.TrimSpace(parts[0])
	isBase64 := false
	for _, p := range parts[1:] {
		if strings.TrimSpace(p) == "base64" {
			isBase64 = true
		}
	}
	payload := s[comma+1:]
	if !isBase64 {
		unescaped, err := url.QueryUnescape(payload)
		if err != nil {
			return "", nil, false
		}
		return mime, []byte(unescaped), len(unescaped) > 0
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
		if err != nil {
			return "", nil, false
		}
	}
	return mime, raw, len(raw) > 0
}

func decodeImageBytes(mime string, raw []byte) image.Image {
	switch mime {
	case "image/png", "image/jpeg", "image/gif":
		if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil && img != nil && img.Bounds().Dx() > 0 && img.Bounds().Dy() > 0 {
			return img
		}
	}
	if runtime.GOOS != "darwin" {
		return nil
	}
	if mime == "image/svg+xml" {
		return rasterizeSVGWithQuickLook(raw)
	}
	return rasterizeWithSips(mime, raw)
}

func rasterizeSVGWithQuickLook(raw []byte) image.Image {
	tmpDir, err := os.MkdirTemp("", "devportal-svg-*")
	if err != nil {
		return nil
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	svgPath := filepath.Join(tmpDir, "icon.svg")
	if err := os.WriteFile(svgPath, raw, 0o600); err != nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "/usr/bin/qlmanage", "-t", "-s", "512", "-o", tmpDir, svgPath).Run(); err != nil {
		return nil
	}
	pngBytes, err := os.ReadFile(svgPath + ".png")
	if err != nil {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		return nil
	}
	return img
}

func rasterizeWithSips(mime string, raw []byte) image.Image {
	tmpDir, err := os.MkdirTemp("", "devportal-icon-*")
	if err != nil {
		return nil
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	ext := ".img"
	switch mime {
	case "image/x-icon":
		ext = ".ico"
	case "image/webp":
		ext = ".webp"
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	}
	inPath := filepath.Join(tmpDir, "in"+ext)
	outPath := filepath.Join(tmpDir, "out.png")
	if err := os.WriteFile(inPath, raw, 0o600); err != nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "/usr/bin/sips", "-s", "format", "png", inPath, "--out", outPath).Run(); err != nil {
		return nil
	}
	pngBytes, err := os.ReadFile(outPath)
	if err != nil {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		return nil
	}
	return img
}

func renderSquareIconCanvas(src image.Image, size int, applyInset bool) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 || size <= 0 {
		return dst
	}

	maxDim := float64(size)
	if applyInset {
		maxDim = float64(size) * 0.84
	}
	scale := math.Min(maxDim/float64(srcW), maxDim/float64(srcH))
	targetW := int(math.Max(1, math.Round(float64(srcW)*scale)))
	targetH := int(math.Max(1, math.Round(float64(srcH)*scale)))
	if targetW > size {
		targetW = size
	}
	if targetH > size {
		targetH = size
	}

	scaled := resizeNRGBA(src, targetW, targetH)
	offX := (size - targetW) / 2
	offY := (size - targetH) / 2
	for y := 0; y < targetH; y++ {
		srcRow := y * scaled.Stride
		dstRow := (y+offY)*dst.Stride + offX*4
		copy(dst.Pix[dstRow:dstRow+targetW*4], scaled.Pix[srcRow:srcRow+targetW*4])
	}
	return dst
}

func resizeNRGBA(src image.Image, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	rgba := image.NewNRGBA(image.Rect(0, 0, srcW, srcH))
	for y := 0; y < srcH; y++ {
		for x := 0; x < srcW; x++ {
			rgba.Set(x, y, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}

	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(srcW) / float64(dstW)
	yRatio := float64(srcH) / float64(dstH)

	for dy := 0; dy < dstH; dy++ {
		sy0 := float64(dy) * yRatio
		sy1 := float64(dy+1) * yRatio
		for dx := 0; dx < dstW; dx++ {
			sx0 := float64(dx) * xRatio
			sx1 := float64(dx+1) * xRatio

			if xRatio >= 1 && yRatio >= 1 {
				// Box / area-average downsampling (premultiplied alpha).
				ix0 := int(math.Floor(sx0))
				iy0 := int(math.Floor(sy0))
				ix1 := int(math.Ceil(sx1))
				iy1 := int(math.Ceil(sy1))
				if ix1 > srcW {
					ix1 = srcW
				}
				if iy1 > srcH {
					iy1 = srcH
				}
				var rSum, gSum, bSum, aSum, wSum float64
				for sy := iy0; sy < iy1; sy++ {
					wy := math.Min(float64(sy+1), sy1) - math.Max(float64(sy), sy0)
					if wy <= 0 {
						continue
					}
					for sx := ix0; sx < ix1; sx++ {
						wx := math.Min(float64(sx+1), sx1) - math.Max(float64(sx), sx0)
						if wx <= 0 {
							continue
						}
						w := wx * wy
						off := sy*rgba.Stride + sx*4
						a := float64(rgba.Pix[off+3]) / 255.0
						rSum += float64(rgba.Pix[off+0]) * a * w
						gSum += float64(rgba.Pix[off+1]) * a * w
						bSum += float64(rgba.Pix[off+2]) * a * w
						aSum += a * w
						wSum += w
					}
				}
				if wSum > 0 && aSum > 0 {
					outOff := dy*dst.Stride + dx*4
					dst.Pix[outOff+0] = clampByte(rSum / aSum)
					dst.Pix[outOff+1] = clampByte(gSum / aSum)
					dst.Pix[outOff+2] = clampByte(bSum / aSum)
					dst.Pix[outOff+3] = clampByte((aSum / wSum) * 255.0)
				}
			} else {
				// Bilinear interpolation for upscaling (premultiplied alpha).
				sx := (float64(dx)+0.5)*xRatio - 0.5
				sy := (float64(dy)+0.5)*yRatio - 0.5
				if sx < 0 {
					sx = 0
				}
				if sy < 0 {
					sy = 0
				}
				x0 := int(math.Floor(sx))
				y0 := int(math.Floor(sy))
				x1 := x0 + 1
				y1 := y0 + 1
				if x0 >= srcW {
					x0 = srcW - 1
				}
				if y0 >= srcH {
					y0 = srcH - 1
				}
				if x1 >= srcW {
					x1 = srcW - 1
				}
				if y1 >= srcH {
					y1 = srcH - 1
				}
				fx := sx - float64(x0)
				fy := sy - float64(y0)
				w00 := (1 - fx) * (1 - fy)
				w10 := fx * (1 - fy)
				w01 := (1 - fx) * fy
				w11 := fx * fy

				sample := func(x, y int) (r, g, b, a float64) {
					off := y*rgba.Stride + x*4
					a = float64(rgba.Pix[off+3]) / 255.0
					return float64(rgba.Pix[off+0]) * a, float64(rgba.Pix[off+1]) * a, float64(rgba.Pix[off+2]) * a, a
				}
				r00, g00, b00, a00 := sample(x0, y0)
				r10, g10, b10, a10 := sample(x1, y0)
				r01, g01, b01, a01 := sample(x0, y1)
				r11, g11, b11, a11 := sample(x1, y1)

				a := a00*w00 + a10*w10 + a01*w01 + a11*w11
				if a > 0 {
					r := r00*w00 + r10*w10 + r01*w01 + r11*w11
					g := g00*w00 + g10*w10 + g01*w01 + g11*w11
					bl := b00*w00 + b10*w10 + b01*w01 + b11*w11
					outOff := dy*dst.Stride + dx*4
					dst.Pix[outOff+0] = clampByte(r / a)
					dst.Pix[outOff+1] = clampByte(g / a)
					dst.Pix[outOff+2] = clampByte(bl / a)
					dst.Pix[outOff+3] = clampByte(a * 255.0)
				}
			}
		}
	}
	return dst
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}
