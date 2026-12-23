//go:build !windows

package setup

import (
	"regexp"
	"strings"
)

const launcherName = "entraws"

// AWS tools split the command at spaces, each in its own way.
var runnableHome = regexp.MustCompile("^[^\\s\\v\\p{Z}\\x{FEFF}'\"$;&|<>()`*?\\\\]+$")

func shortPath(path string) string { return path }

// launcherScript looks in PATH when the program has moved. It skips itself, because
// its own folder can be in PATH.
func launcherScript(binaryPath string) (string, error) {
	quoted := "'" + strings.ReplaceAll(binaryPath, "'", `'\''`) + "'"
	return `#!/bin/sh
entraws=` + quoted + `
if [ ! -x "$entraws" ]; then
	entraws=
	set -f
	IFS=:
	for folder in $PATH; do
		if [ -f "$folder/entraws" ] && [ -x "$folder/entraws" ] && ! [ "$folder/entraws" -ef "$0" ]; then
			entraws=$folder/entraws
			break
		fi
	done
fi
if [ -z "$entraws" ]; then
	echo "entraws: not found. Install it again, then run entraws setup" >&2
	exit 1
fi
exec "$entraws" "$@"
`, nil
}
