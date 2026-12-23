package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	"github.com/itsthangtran/entraws/internal/atomicfile"
	"github.com/itsthangtran/entraws/internal/usererr"
)

func launcherPath(home string) string {
	return filepath.Join(home, ".entraws", "bin", launcherName)
}

// InstalledPath returns a path to this program that an upgrade keeps. The entry in
// PATH is better than the real path, which holds the version with Homebrew.
func InstalledPath() (string, error) {
	running, err := os.Executable()
	if err != nil {
		return "", err
	}
	found, err := exec.LookPath("entraws")
	if err != nil {
		return running, nil
	}
	if found, err = filepath.Abs(found); err != nil {
		return running, nil
	}
	runningInfo, err := os.Stat(running)
	if err != nil {
		return "", err
	}
	if foundInfo, err := os.Stat(found); err == nil && os.SameFile(runningInfo, foundInfo) {
		return found, nil
	}
	return running, nil
}

// usablePath returns path, or its short Windows name when allowed does not match path.
func usablePath(path string, allowed *regexp.Regexp) (string, error) {
	if allowed.MatchString(path) {
		return path, nil
	}
	if short := shortPath(path); allowed.MatchString(short) {
		return short, nil
	}
	return "", usererr.New("This path contains a space, a quote or a special character, so AWS tools cannot run entraws from it: %s", path)
}

// writeLauncher keeps the command in the AWS config the same after every upgrade.
func writeLauncher(home, binaryPath string) error {
	script, err := launcherScript(binaryPath)
	if err != nil {
		return err
	}
	path := launcherPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, []byte(script), 0o755)
}
