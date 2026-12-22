package platform

import (
	"os"
	"path/filepath"
	"runtime"
)

// VCRuntimeAvailable reports whether the Visual C++ runtime that llama.cpp's
// Windows builds import (vcruntime140_1.dll, added after the first VC++ 2015
// redistributables) can be loaded by the llama-server in serverDir: Windows
// looks next to the exe first, then in System32. It is true on other systems.
// It is a variable so tests do not depend on the machine they run on.
var VCRuntimeAvailable = func(serverDir string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	for _, dir := range []string{serverDir, filepath.Join(root, "System32")} {
		if _, err := os.Stat(filepath.Join(dir, "vcruntime140_1.dll")); err == nil {
			return true
		}
	}
	return false
}

func ServerBinaryName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

func SetupScriptName() string {
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		return "setup.sh"
	}
	return "setup.ps1"
}

const maxHotkeys = 8

// maxWindowsHotkeys is the size of the Windows hotkey id pool (hotkey_windows.go).
const maxWindowsHotkeys = maxHotkeys

// HotkeyLimit is how many hotkeys one run can register. Windows and Linux keep
// up to maxHotkeys (one per profile); macOS holds a single grab.
func HotkeyLimit() int {
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		return maxHotkeys
	}
	return 1
}

func PasteShortcut() string {
	if runtime.GOOS == "darwin" {
		return "Cmd+V"
	}
	return "Ctrl+V"
}

// UndoShortcut is only named in messages; the app never sends it.
func UndoShortcut() string {
	if runtime.GOOS == "darwin" {
		return "Cmd+Z"
	}
	return "Ctrl+Z"
}

// CompletionNotification returns the generic title and body for the
// completion notification. It deliberately omits the source text,
// translation, and language names so sensitive text is not leaked on
// a shared screen.
func CompletionNotification() (string, string) {
	return "Translation ready", "Translation ready in the clipboard. Press " + PasteShortcut() + " to paste."
}
