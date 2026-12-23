package setup

import (
	"regexp"
	"strings"

	"golang.org/x/sys/windows"
)

const launcherName = "entraws.cmd"

var (
	runnableHome   = regexp.MustCompile(`^[A-Za-z0-9_:\\.~+@-]+$`)
	printableASCII = regexp.MustCompile(`^[\x20-\x7e]+$`)
)

// shortPath returns the 8.3 name, or the same path when the drive has none.
func shortPath(path string) string {
	long, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	length, err := windows.GetShortPathName(long, &buffer[0], uint32(len(buffer)))
	if err != nil || int(length) > len(buffer) {
		return path
	}
	return windows.UTF16ToString(buffer[:length])
}

// launcherScript looks in PATH when the program has moved. It looks for entraws.exe,
// so it never finds itself.
func launcherScript(binaryPath string) (string, error) {
	// cmd reads the file in the code page of the console.
	usable, err := usablePath(binaryPath, printableASCII)
	if err != nil {
		return "", err
	}
	script := `@echo off
setlocal
set "entraws=` + strings.ReplaceAll(usable, "%", "%%") + `"
if not exist "%entraws%" for %%i in (entraws.exe) do set "entraws=%%~$PATH:i"
if not exist "%entraws%" goto missing
"%entraws%" %*
exit /b %errorlevel%
:missing
echo entraws: not found. Install it again, then run entraws setup>&2
exit /b 1
`
	return strings.ReplaceAll(script, "\n", "\r\n"), nil
}
