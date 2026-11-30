package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type PortalService struct {
	app      *application.App
	portal   *Portal
	stopPoll context.CancelFunc
}

func NewPortalService(app *application.App, portal *Portal) *PortalService {
	s := &PortalService{app: app, portal: portal}
	portal.EmitStatus = func(view AppView) {
		app.Event.Emit("app-status", view)
	}
	portal.EmitLog = func(event LogEvent) {
		app.Event.Emit("app-log", event)
	}
	portal.EmitGateway = func(status GatewayStatus) {
		app.Event.Emit("gateway-status", status)
	}
	portal.EmitAppsChanged = func(event AppsChangedEvent) {
		app.Event.Emit("apps-changed", event)
	}
	portal.EmitCategoriesChanged = func(event CategoriesChangedEvent) {
		app.Event.Emit("categories-changed", event)
	}
	portal.EmitControlAPI = func(status ControlAPIStatus) {
		app.Event.Emit("control-api-status", status)
	}
	portal.EmitLauncherShortcuts = func(status LauncherShortcutsStatus) {
		app.Event.Emit("launcher-shortcuts-status", status)
	}
	return s
}

func (s *PortalService) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	s.portal.startIdleWatcher()
	if err := s.portal.StartControlAPI(); err != nil {
		log.Printf("control api: %v", err)
	}
	s.portal.syncTailnet()
	s.portal.syncLauncherShortcutsAsync()
	pollCtx, cancel := context.WithCancel(context.Background())
	s.stopPoll = cancel
	go pollForUpdates(pollCtx, s.app)
	return nil
}

func (s *PortalService) GetLauncherShortcutsStatus() LauncherShortcutsStatus {
	return s.portal.LauncherShortcutsStatus()
}

func (s *PortalService) SetLauncherShortcutsEnabled(enabled bool) (LauncherShortcutsStatus, error) {
	return s.portal.SetLauncherShortcutsEnabled(enabled)
}

func (s *PortalService) SyncLauncherShortcuts() (LauncherShortcutsStatus, error) {
	return s.portal.SyncLauncherShortcuts()
}

func (s *PortalService) OpenLauncherShortcutsDir() error {
	return s.portal.OpenLauncherShortcutsDir()
}

func (s *PortalService) GetControlAPIStatus() ControlAPIStatus {
	return s.portal.ControlAPIStatus()
}

func (s *PortalService) GetTailnetSettings() TailnetSettings {
	return s.portal.tailnetSettings()
}

func (s *PortalService) SetTailnetSettings(settings TailnetSettings) (TailnetSettings, error) {
	return s.portal.setTailnetSettings(settings)
}

func (s *PortalService) GetTailnetStatus() TailnetStatus {
	return s.portal.tailnetStatus()
}

func (s *PortalService) OpenTailnetURL(login bool) error {
	status := s.portal.tailnetStatus()
	raw := status.PortalURL
	if login {
		raw = status.LoginURL
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return errString("Tailscale の URL がまだ利用できません")
	}
	return s.app.Browser.OpenURL(parsed.String())
}

func (s *PortalService) SetControlAPIPort(port uint16) (ControlAPIStatus, error) {
	err := s.portal.SetControlAPIPort(port)
	return s.portal.ControlAPIStatus(), err
}

func (s *PortalService) RotateControlAPIToken() (ControlAPIStatus, error) {
	return s.portal.RotateControlAPIToken()
}

func (s *PortalService) StartGateway() (GatewayStatus, error) {
	err := s.portal.StartGateway()
	return s.portal.GatewayStatus(), err
}

func (s *PortalService) SetGatewayPort(port uint16) (GatewayStatus, error) {
	err := s.portal.SetGatewayPort(port)
	return s.portal.GatewayStatus(), err
}

func (s *PortalService) StopGateway() GatewayStatus {
	s.portal.StopGateway()
	return s.portal.GatewayStatus()
}

func (s *PortalService) GetGatewayStatus() GatewayStatus {
	return s.portal.GatewayStatus()
}

func (s *PortalService) SetPinned(id string, pinned bool) (AppView, error) {
	view, err := s.portal.SetPinned(id, pinned)
	if err != nil {
		return AppView{}, err
	}
	return view, nil
}

func (s *PortalService) ServiceShutdown() error {
	if s.stopPoll != nil {
		s.stopPoll()
		s.stopPoll = nil
	}
	s.portal.StopAll()
	return nil
}

func (s *PortalService) AppVersion() string {
	return runningVersion()
}

func (s *PortalService) GetUpdateChannel() UpdateChannel {
	return s.portal.UpdateChannel()
}

func (s *PortalService) SetUpdateChannel(channel string) (UpdateChannel, error) {
	prev := s.portal.UpdateChannel()
	next, err := s.portal.SetUpdateChannel(channel)
	if err != nil {
		return prev, err
	}
	if next != prev && s.app != nil {
		go checkForUpdatesSilently(context.Background(), s.app)
	}
	return next, nil
}

func (s *PortalService) CheckForUpdates() {
	go runCheckAndInstall(s.app)
}

func (s *PortalService) SkipUpdate(version string) {
	if s.app == nil || s.app.Updater == nil {
		return
	}
	s.app.Updater.SkipVersion(version)
}

func (s *PortalService) RestartToUpdate() error {
	if s.app == nil || s.app.Updater == nil {
		return fmt.Errorf("updater が初期化されていません")
	}
	return s.app.Updater.Restart(context.Background())
}

func (s *PortalService) ListApps() ([]AppView, error) {
	if s.portal.EmitGateway != nil {
		s.portal.EmitGateway(s.portal.GatewayStatus())
	}
	return s.portal.Views(), nil
}

func (s *PortalService) UpsertApp(input AppInput) (AppView, error) {
	entry, err := s.portal.Upsert(input)
	if err != nil {
		return AppView{}, err
	}
	s.portal.emitView(entry.ID)
	inner := s.portal.lock()
	found, findErr := findEntry(inner, entry.ID)
	view := viewFor(inner, found)
	s.portal.unlock()
	if findErr != nil {
		return AppView{}, findErr
	}
	return view, nil
}

func (s *PortalService) DeleteApp(id string) error {
	return s.portal.Delete(id)
}

func (s *PortalService) ReorderApps(ids []string) ([]AppView, error) {
	return s.portal.Reorder(ids)
}

func (s *PortalService) SetBoardPinned(id string, pinned bool) error {
	return s.portal.SetBoardPinned(id, pinned)
}

func (s *PortalService) ListCategories() ([]CategoryEntry, error) {
	return s.portal.Categories(), nil
}

func (s *PortalService) UpsertCategory(id string, name string, color string) (CategoryEntry, error) {
	return s.portal.UpsertCategory(id, name, color)
}

func (s *PortalService) DeleteCategory(id string) error {
	return s.portal.DeleteCategory(id)
}

func (s *PortalService) ReorderCategories(ids []string) ([]CategoryEntry, error) {
	return s.portal.ReorderCategories(ids)
}

func (s *PortalService) StartApp(id string) (AppView, error) {
	view, err := s.portal.Start(id)
	if err != nil {
		return AppView{}, err
	}
	s.portal.emitStatus(view)
	return view, nil
}

func (s *PortalService) StopApp(id string) (AppView, error) {
	view, err := s.portal.Stop(id)
	if err != nil {
		return AppView{}, err
	}
	s.portal.emitStatus(view)
	return view, nil
}

func (s *PortalService) GetLogs(id string) ([]LogEvent, error) {
	return s.portal.LogsFor(id), nil
}

func (s *PortalService) GetConfigPath() (string, error) {
	return s.portal.ConfigPath()
}

func (s *PortalService) PickFolder() (string, error) {
	path, err := s.app.Dialog.OpenFile().
		SetTitle("対象フォルダを選択").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
	if err != nil {
		return "", err
	}
	return path, nil
}

func (s *PortalService) OpenAppURL(raw string) error {
	opened, err := s.portal.PrepareHostnameURL(raw)
	if err != nil {
		return err
	}
	return s.app.Browser.OpenURL(opened)
}

func (s *PortalService) OpenConfigPath() error {
	path, err := s.portal.ConfigPath()
	if err != nil {
		return err
	}
	return openInFileManager(filepath.Dir(path))
}

func openInFileManager(dir string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", dir)
	case "windows":
		cmd = exec.Command("explorer", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("フォルダを開けませんでした: %w", err)
	}
	return nil
}
