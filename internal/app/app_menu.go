package app

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/ypsilonmeister/clipboard-translator/internal/config"
	"github.com/ypsilonmeister/clipboard-translator/internal/llamaserver"
	"github.com/ypsilonmeister/clipboard-translator/internal/models"
	"github.com/ypsilonmeister/clipboard-translator/internal/platform"
	"github.com/ypsilonmeister/clipboard-translator/internal/settings"
	"github.com/ypsilonmeister/clipboard-translator/internal/update"
)

// Command IDs of the app-specific tray menu items.
const (
	cmdCheckUpdate          = platform.FirstAppCommand + 1
	cmdDoUpdate             = platform.FirstAppCommand + 2
	cmdOpenConfig           = platform.FirstAppCommand + 3
	cmdPlamoLicense         = platform.FirstAppCommand + 4
	cmdCancel               = platform.FirstAppCommand + 5
	cmdHistoryClear         = platform.FirstAppCommand + 7
	cmdSettings             = platform.FirstAppCommand + 8
	cmdUnloadModel          = platform.FirstAppCommand + 10
	cmdQuickstart           = platform.FirstAppCommand + 11
	cmdTranslateClipboard   = platform.FirstAppCommand + 13
	cmdTranslateAPIToggle   = platform.FirstAppCommand + 14
	cmdCopyConnectionInfo   = platform.FirstAppCommand + 15
	cmdRegenerateToken      = platform.FirstAppCommand + 16
	cmdRetranslate          = platform.FirstAppCommand + 17
	cmdRetryDesktop         = platform.FirstAppCommand + 12
	cmdChooseShortcuts      = platform.FirstAppCommand + 13
	cmdModelBase            = platform.FirstAppCommand + 100 // + index into models.Catalog
	cmdHistoryBase          = platform.FirstAppCommand + 300 // translation; + index into history (newest first)
	cmdHistorySourceBase    = cmdHistoryBase + historySize
	cmdHistoryBilingualBase = cmdHistorySourceBase + historySize
)

func backendLabel(name string) string {
	switch name {
	case "":
		return "configured"
	case "cpu":
		return "CPU"
	case "cuda":
		return "GPU (CUDA)"
	case "vulkan":
		return "GPU (Vulkan)"
	case "metal":
		return "GPU (Metal)"
	}
	return name
}

func versionLabel() string {
	if update.VersionParts(version) == nil {
		return "Clipboard Translator (development build)"
	}
	return "Clipboard Translator " + version
}

// hotkeyProblemLines are disabled menu lines for hotkeys that are not active
// right now (Issue #67). They are derived from the current registration, so a
// successful registration from Settings removes them. On macOS they are the
// readable route to the problem when notifications are not allowed, since the
// tooltip only shows on hover.
func (a *app) hotkeyProblemLines() []platform.MenuItem {
	if !a.hotkeyProblemMenu || a.desktopStatus().Wayland {
		return nil
	}
	var items []platform.MenuItem
	if a.hasNoHotkey() {
		items = append(items, platform.MenuItem{Label: "Hotkey " + a.conf.Profiles[0].Hotkey + " is not active (used by another app?)", Disabled: true})
	}
	for _, e := range a.extras {
		if e.hk != nil {
			continue
		}
		p := a.conf.Profiles[e.profile]
		why := "used by another app?"
		if e.limited {
			why = "this build holds fewer hotkeys"
		}
		items = append(items, platform.MenuItem{Label: "Hotkey " + p.Hotkey + " (" + p.Label() + ") is not active (" + why + ")", Disabled: true})
	}
	if len(items) > 0 {
		items = append(items, platform.MenuItem{Separator: true})
	}
	return items
}

// buildMenu is the app-specific part of the tray menu. It runs each time the
// menu opens, so availability and the update entry reflect the current state.
func (a *app) buildMenu() []platform.MenuItem {
	items := a.hotkeyProblemLines()
	items = append(items, platform.MenuItem{ID: cmdSettings, Label: "Settings..."}, platform.MenuItem{ID: cmdQuickstart, Label: "Quick start"})
	if runtime.GOOS == "linux" {
		items = append(items, platform.MenuItem{ID: cmdTranslateClipboard, Label: "Translate clipboard"})
	}
	if a.chromeOSProfile() {
		items = append(items,
			platform.MenuItem{ID: cmdTranslateAPIToggle, Label: "Chrome extension endpoint", Checked: a.conf.TranslateAPIEnabled},
			platform.MenuItem{ID: cmdCopyConnectionInfo, Label: "Copy connection info"},
			platform.MenuItem{ID: cmdRegenerateToken, Label: "Regenerate token"})
		if a.conf.TranslateAPIEnabled {
			items = append(items, platform.MenuItem{Label: "ChromeOS: enable port forwarding for TCP " + translateAPIPort, Disabled: true})
		}
	}
	if s := a.desktopStatus(); s.Wayland {
		label := "Wayland: waiting for desktop permissions"
		if s.Ready {
			label = "Wayland connected (manual paste)"
		} else if s.ChooseKeys || s.Binding == "unbound" {
			label = "Wayland: shortcut keys not chosen"
		} else if s.Retry {
			label = "Wayland permissions need attention"
		} else if waylandPartial(s) {
			label = "Wayland connected (some features unavailable)"
		}
		if s.Manual {
			label = "Manual mode (hotkey unavailable)"
		}
		items = append(items, platform.MenuItem{Label: label, Disabled: true})
		for _, line := range capabilityLines(s) {
			items = append(items, platform.MenuItem{Label: line, Disabled: true})
		}
		items = append(items, platform.MenuItem{ID: cmdRetryDesktop, Label: "Retry Wayland permissions", Disabled: !s.Retry})
		if _, ok := a.cb.(platform.ShortcutChooser); ok && !s.Manual {
			items = append(items, platform.MenuItem{ID: cmdChooseShortcuts, Label: "Choose shortcut keys…", Disabled: !s.ChooseKeys})
		}
	}
	if a.translating || a.capturing != nil || a.pendingRead != nil || a.pendingResult != nil {
		items = append(items, platform.MenuItem{ID: cmdCancel, Label: "Cancel translation"}, platform.MenuItem{Separator: true})
	}
	if a.fallbackInUse() {
		items = append(items, platform.MenuItem{Label: "Engine: CPU - " + backendLabel(config.CurrentBackend(a.conf.ServerFile)) + " engine did not start", Disabled: true})
	}
	items = append(items, platform.MenuItem{ID: cmdUnloadModel, Label: "Unload model", Disabled: !a.canUnloadModel()})
	var modelSub []platform.MenuItem
	modelBusy := a.busy()
	for i, m := range models.Catalog {
		if !m.Installed(a.dir) {
			continue
		}
		modelSub = append(modelSub, platform.MenuItem{
			ID:       cmdModelBase + i,
			Label:    m.Name + " (" + m.SizeLabel + ")",
			Checked:  a.isModelActive(m),
			Disabled: modelBusy,
		})
	}
	if len(modelSub) >= 2 {
		items = append(items, platform.MenuItem{Label: "Translation model", Sub: modelSub})
	}
	again, canRetranslate, _ := a.retranslateState()
	items = append(items, platform.MenuItem{ID: cmdRetranslate, Label: again, Disabled: !canRetranslate})
	var recent, copyOptions []platform.MenuItem
	for i, e := range a.hist.Items() {
		recent = append(recent, platform.MenuItem{ID: cmdHistoryBase + i, Label: historyLabel(e)})
		copyOptions = append(copyOptions, platform.MenuItem{Label: historyLabel(e), Sub: []platform.MenuItem{
			{ID: cmdHistorySourceBase + i, Label: "Copy original"},
			{ID: cmdHistoryBilingualBase + i, Label: "Copy original + translation"},
		}})
	}
	if len(recent) == 0 {
		recent = []platform.MenuItem{{Label: "(nothing yet)", Disabled: true}}
		if a.lastJob.holdsText() {
			// A translation equal to its source is not in the list, but its text
			// is still kept for "Translate again".
			recent = append(recent, platform.MenuItem{Separator: true}, platform.MenuItem{ID: cmdHistoryClear, Label: "Clear history"})
		}
	} else {
		recent = append(recent, platform.MenuItem{Label: "Copy original or both", Sub: copyOptions}, platform.MenuItem{Separator: true}, platform.MenuItem{ID: cmdHistoryClear, Label: "Clear history"})
	}
	items = append(items, platform.MenuItem{Label: "Recent translations (click to copy)", Sub: recent})

	items = append(items, platform.MenuItem{Separator: true})
	switch {
	case a.checking:
		items = append(items, platform.MenuItem{Label: "Checking for updates...", Disabled: true})
	case a.latest.Tag != "" && update.IsNewerVersion(a.latest.Tag, version):
		items = append(items, platform.MenuItem{ID: cmdDoUpdate, Label: "Update to " + a.latest.Tag + "..."})
	default:
		items = append(items, platform.MenuItem{ID: cmdCheckUpdate, Label: "Check for updates"})
	}
	items = append(items,
		platform.MenuItem{ID: cmdOpenConfig, Label: "Open config.json"},
		platform.MenuItem{Separator: true},
		platform.MenuItem{ID: cmdPlamoLicense, Label: "Built with PLaMo (license)"},
		platform.MenuItem{Label: versionLabel(), Disabled: true},
	)
	return items
}

const cancelledStatus = "Clipboard Translator - translation cancelled"

// handleCommand runs one app-specific menu command. It runs on the UI thread.
func (a *app) handleCommand(id int) {
	switch {
	case id == cmdTranslateAPIToggle && a.chromeOSProfile():
		req := settings.NewActionRequest("translate_api", strconv.FormatBool(!a.conf.TranslateAPIEnabled), time.Second)
		a.handleSettingsRequest(req)
		if rep := <-req.Reply; rep.Err != nil {
			a.tray.Notify("Clipboard Translator", "Could not change translation endpoint: "+rep.Err.Error(), true)
		}
	case id == cmdCopyConnectionInfo && a.chromeOSProfile():
		a.copyConnectionInfo()
	case id == cmdRegenerateToken && a.chromeOSProfile():
		req := settings.NewActionRequest("translate_api_regenerate", "", time.Second)
		a.handleSettingsRequest(req)
		if rep := <-req.Reply; rep.Err != nil {
			a.tray.Notify("Clipboard Translator", "Could not regenerate token: "+rep.Err.Error(), true)
		} else {
			a.copyConnectionInfo()
		}
	case id == cmdTranslateClipboard:
		a.startClipboardTranslation()
	case id == cmdRetranslate:
		a.retranslateLast()
	case id == cmdRetryDesktop:
		a.retryDesktop()
	case id == cmdChooseShortcuts:
		a.chooseShortcuts()
	case id >= cmdHistoryBilingualBase && id < cmdHistoryBilingualBase+historySize:
		a.copyHistoryText(id-cmdHistoryBilingualBase, "bilingual")
	case id >= cmdHistorySourceBase && id < cmdHistorySourceBase+historySize:
		a.copyHistoryText(id-cmdHistorySourceBase, "original")
	case id >= cmdHistoryBase && id < cmdHistoryBase+historySize:
		a.copyHistoryText(id-cmdHistoryBase, "translation")
	case id >= cmdModelBase && id < cmdModelBase+len(models.Catalog):
		a.switchModelFromMenu(id - cmdModelBase)
	case id == cmdUnloadModel:
		a.unloadModel()
	case id == cmdCancel:
		if a.translating || a.capturing != nil || a.pendingRead != nil || a.pendingResult != nil {
			log.Print("translation cancelled from the menu")
			a.abortTranslation()
			a.setTransientStatus(cancelledStatus)
		}
	case id == cmdSettings:
		a.openSettings()
	case id == cmdQuickstart:
		a.showQuickstart()
	case id == cmdHistoryClear:
		a.hist.Clear()
		a.lastJob = nil
	case id == cmdCheckUpdate:
		a.startUpdateCheck()
	case id == cmdDoUpdate:
		a.startUpdate()
	case id == cmdOpenConfig:
		a.openConfigFile()
	case id == cmdPlamoLicense:
		if err := a.openURL(update.PlamoLicenseURL); err != nil {
			log.Printf("could not open license URL: %v", err)
			a.tray.Notify("Clipboard Translator", "Could not open "+update.PlamoLicenseURL+": "+err.Error(), true)
		}
	}
}

// openConfigFile opens config.json in the user's associated JSON editor, or
// with a fallback editor on Windows. If both fail, it notifies the user how to
// edit the file manually.
func (a *app) openConfigFile() {
	path := filepath.Join(a.dir, "config.json")
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if err := a.openConfigEditor(path); err != nil {
		log.Printf("could not open config.json: %v", err)
		a.tray.Notify("Clipboard Translator", "Could not open config.json ("+path+"). You can open it manually in any text editor, edit the hotkey, and restart the app.", true)
	}
}

// openConfigEditor is shared by the tray and startup recovery, before a tray exists.
func (a *app) openConfigEditor(path string) error {
	if err := a.openURL(path); err != nil {
		if a.fallbackEditor != nil && a.fallbackEditor(path) == nil {
			log.Printf("opened config.json with fallback editor after opener failed: %v", err)
			return nil
		}
		return err
	}
	return nil
}

// switchModelFromMenu switches to models.Catalog[idx] from the tray menu.
func (a *app) switchModelFromMenu(idx int) {
	if a.busy() {
		return
	}
	if idx < 0 || idx >= len(models.Catalog) {
		return
	}
	target := models.Catalog[idx]
	if a.isModelActive(target) {
		return
	}
	e, err := a.checkModelSwitch(target.Key)
	if err != nil {
		log.Printf("could not switch model: %v", err)
		a.notify("Clipboard Translator", err.Error(), true, platform.NoticeOptions{ID: platform.NoticeIDEngine})
		return
	}
	_ = a.switchModel(e)
}

// copyHistoryText copies the selected representation without pasting it.
func (a *app) copyHistoryText(i int, kind string) {
	items := a.hist.Items()
	if i < 0 || i >= len(items) || a.cb == nil {
		return
	}
	text := items[i].Translated
	switch kind {
	case "original":
		text = items[i].Source
	case "bilingual":
		text = formatBilingual(items[i].Source, items[i].Translated)
	}
	a.abortTranslation() // an older translation must not overwrite this explicit copy
	a.finishHistoryCopy(text)
}

// saveConfig writes changed keys to config.json and tells the user if that fails.
func (a *app) saveConfig(set map[string]any) {
	if err := config.UpdateFile(a.dir, set); err != nil {
		log.Printf("could not save config.json: %v", err)
		a.tray.Notify("Clipboard Translator", "The change works now but could not be saved to config.json: "+err.Error(), true)
	}
}

// noHotkey stands in when no hotkey could be registered at all.
type noHotkey struct{}

// noHotkeyTip is the tooltip while no hotkey is registered.
const noHotkeyTip = "Clipboard Translator - no hotkey (open Settings... from the tray menu to choose another hotkey)"

// hasNoHotkey reports whether the app is running without a registered hotkey.
func (a *app) hasNoHotkey() bool {
	_, none := a.hotkey.(noHotkey)
	return none
}

func (noHotkey) Pressed() (bool, error) { return false, nil }
func (noHotkey) Close() error           { return nil }

// switchBackend restarts the server with another installed llama.cpp build. If
// that does not come up, the previous settings are restored. What counts as
// "another" build is decided by the server that runs, not by config.json: after
// a CPU fallback, choosing the configured GPU tries it again.
func (a *app) switchBackend(name string) {
	defer a.beginServerWork()()
	if name == a.runningBackend() {
		if name != config.CurrentBackend(a.conf.ServerFile) {
			a.keepRunningBackend(name)
		}
		return
	}
	// When the CPU fallback is what runs, the preferred engine has already
	// failed once; going back straight to the CPU saves loading the model on it
	// again just to see it fail.
	wasFallback := a.onFallback()
	newConf := a.conf
	newConf.ServerFile, newConf.GPULayers = config.BackendSettings(name)
	paths, err := config.ResolvePaths(a.dir, newConf)
	if err != nil {
		a.notify("Clipboard Translator", "Could not switch the engine: "+err.Error(), true, a.switchNotice())
		return
	}
	log.Printf("switching engine to %s", name)
	a.abortTranslation() // the server it was talking to is about to go away
	a.modelUnloaded = false
	a.updateReadyTip()
	a.sup.Stop()
	// Start the chosen build itself, without the CPU fallback of startServer:
	// silently running on the CPU would misrepresent the active engine in Settings.
	err = a.sup.Start(paths.Server, newConf.GPULayers, "switching engine")
	if err == nil {
		a.conf, a.paths = newConf, paths
		a.clearFallback()
		a.activeBackend = name
		a.cancelTransientStatus()
		a.tray.SetStatus(a.readyTip)
		a.saveConfig(map[string]any{"server_file": a.conf.ServerFile, "gpu_layers": a.conf.GPULayers})
		a.notify("Clipboard Translator", "Translation engine: "+backendLabel(name), false, engineSuccess)
		return
	}
	if errors.Is(err, llamaserver.ErrQuit) {
		return // the main loop sees the quit request
	}
	log.Printf("engine %s failed: %v; going back", name, err)
	restore := a.startServer
	if wasFallback {
		restore = a.startFallback
	}
	if err := restore(); err != nil {
		if errors.Is(err, llamaserver.ErrQuit) {
			return // the main loop sees the quit request
		}
		// Neither build runs, so nothing is monitoring a server. Say so and
		// leave it to the main loop, which sees the supervisor is idle and
		// retries through the bounded restart policy (or quits cleanly).
		log.Printf("could not restore the previous engine: %v", err)
		a.cancelTransientStatus()
		a.tray.SetStatus("Clipboard Translator - server stopped, restarting...")
		// Translation is unavailable now: say so wherever the switch started.
		a.notify("Clipboard Translator", "Could not switch to "+backendLabel(name)+", and the previous engine did not start either. Trying to recover the translation server...", true, platform.NoticeOptions{ID: platform.NoticeIDEngine})
		return
	}
	a.cancelTransientStatus()
	a.tray.SetStatus(a.readyTip)
	a.notify("Clipboard Translator", "Could not switch to "+backendLabel(name)+"; keeping the previous engine.", true, a.switchNotice())
}

// keepRunningBackend makes the engine that runs now, the CPU fallback, the
// configured one, so the next start does not try the failed engine first.
// Nothing is restarted.
func (a *app) keepRunningBackend(name string) {
	conf := a.conf
	conf.ServerFile, conf.GPULayers = config.BackendSettings(name)
	paths, err := config.ResolvePaths(a.dir, conf)
	if err != nil {
		a.notify("Clipboard Translator", "Could not switch the engine: "+err.Error(), true, a.switchNotice())
		return
	}
	a.conf, a.paths = conf, paths
	a.clearFallback()
	a.activeBackend = name
	a.saveConfig(map[string]any{"server_file": a.conf.ServerFile, "gpu_layers": a.conf.GPULayers})
	log.Printf("engine %s (already running) is now the configured one", name)
	a.notify("Clipboard Translator", "Translation engine: "+backendLabel(name), false, engineSuccess)
}

type updateResult struct {
	info update.ReleaseInfo
	err  error
}

// startUpdateCheck asks GitHub for the latest release in the background. The
// answer comes back on a.updates and is handled by the main loop.
func (a *app) startUpdateCheck() {
	if a.checking {
		return
	}
	if update.VersionParts(version) == nil {
		a.notify("Clipboard Translator", "This is a development build; it has no version to compare.", false, platform.NoticeOptions{ID: platform.NoticeIDUpdate})
		return
	}
	a.checking = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		info, err := update.FetchLatest(ctx, update.LatestReleaseAPI, version)
		a.updates <- updateResult{info, err}
	}()
}

func (a *app) onUpdateResult(u updateResult) {
	a.checking = false
	switch {
	case u.err != nil:
		log.Printf("update check failed: %v", u.err)
		a.notify("Clipboard Translator", "Could not check for updates: "+u.err.Error(), true, platform.NoticeOptions{ID: platform.NoticeIDUpdate})
	case update.IsNewerVersion(u.info.Tag, version):
		a.latest = u.info
		log.Printf("update available: %s (running %s)", u.info.Tag, version)
		a.notify("Clipboard Translator", u.info.Tag+" is available. Open the tray menu and choose Update.", false, platform.NoticeOptions{ID: platform.NoticeIDUpdate})
	default:
		a.latest = update.ReleaseInfo{}
		a.notify("Clipboard Translator", "You have the latest version ("+version+").", false, platform.NoticeOptions{ID: platform.NoticeIDUpdate})
	}
}

// startUpdate updates the way this copy was installed: through install.ps1, by
// pointing at Scoop, or by opening the releases page for a hand-extracted zip.
func (a *app) startUpdate() {
	tag := a.latest.Tag
	ask := a.askYesNo
	if ask == nil {
		ask = platform.AskYesNo
	}
	switch update.DetectInstallKind(a.dir, platform.RecordedInstallLocation()) {
	case update.KindInstaller:
		if !ask("Update to " + tag + "?\n\nThis downloads the new version, closes Clipboard Translator and starts it again.") {
			return
		}
		// The tag is checked here, where the release rules live; the platform
		// code only runs the script at the URL it is given.
		url, err := update.InstallScriptURL(tag)
		if err == nil {
			err = platform.RunInstaller(a.dir, tag, url)
		}
		if err != nil {
			a.tray.Notify("Clipboard Translator", "Could not start the update: "+err.Error(), true)
		}
	case update.KindScoop:
		platform.ShowInfo("This copy was installed with Scoop. To update, run this in a terminal:\n\nscoop update clipboard-translator")
	default:
		if ask("This copy was not installed with the installer, so it cannot update itself.\n\nOpen the releases page to download " + tag + "?") {
			if err := a.openURL(update.ReleasesPage); err != nil {
				log.Printf("could not open releases page: %v", err)
				a.tray.Notify("Clipboard Translator", "Could not open "+update.ReleasesPage+": "+err.Error(), true)
			}
		}
	}
}

// waylandPartial reports a settled partial capability set: nothing is pending
// or waiting, but some capability is permanently missing, so the menu must not
// claim it is still waiting for permissions.
func waylandPartial(s platform.DesktopStatus) bool {
	missing := false
	for _, c := range s.Capabilities() {
		switch c.State {
		case platform.CapabilityMissing:
			missing = true
		case platform.CapabilityAvailable:
		default:
			return false
		}
	}
	return missing
}
