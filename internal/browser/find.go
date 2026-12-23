package browser

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/itsthangtran/entraws/internal/usererr"
)

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func browserPaths() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		var paths []string
		for _, program := range []string{`Google\Chrome\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`} {
			for _, variable := range []string{"LOCALAPPDATA", "ProgramFiles", "ProgramFiles(x86)"} {
				if root := os.Getenv(variable); root != "" {
					paths = append(paths, filepath.Join(root, program))
				}
			}
		}
		return paths
	}
	paths := []string{"/opt/google/chrome/chrome", "/opt/microsoft/msedge/msedge"}
	// Chromium from Snap cannot write to a hidden folder such as ~/.entraws.
	if exists("/snap/bin/chromium") {
		return paths
	}
	for _, name := range []string{"chromium", "chromium-browser"} {
		for _, folder := range filepath.SplitList(os.Getenv("PATH")) {
			if folder != "" {
				paths = append(paths, filepath.Join(folder, name))
			}
		}
	}
	return paths
}

func findBrowser() (string, error) {
	if configured := os.Getenv("ENTRAWS_BROWSER"); configured != "" {
		if exists(configured) {
			return configured, nil
		}
		return "", usererr.New("ENTRAWS_BROWSER does not exist: %s", configured)
	}
	for _, path := range browserPaths() {
		if exists(path) {
			return path, nil
		}
	}
	return "", usererr.New("Install Google Chrome or Microsoft Edge, or set ENTRAWS_BROWSER to a Chromium browser.")
}

func hasScreen() bool {
	return runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}
