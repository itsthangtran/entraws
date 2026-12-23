// Package setup connects the profiles of aws-azure-login to entraws.
package setup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/itsthangtran/entraws/internal/atomicfile"
	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/usererr"
)

type Options struct {
	Home string
	// BinaryPath is the entraws program that the launcher starts.
	BinaryPath      string
	ConfigFile      string
	CredentialsFile string
	DryRun          bool
}

var npxFolder = regexp.MustCompile(`[\\/]_npx[\\/]`)

func readFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		return "", usererr.New("%s is not UTF-8 text.", path)
	}
	return string(data), nil
}

// backUp leaves saved passwords out, so deleting one from the config deletes it for good.
func backUp(path, text string) (string, error) {
	backup := path + ".before-entraws"
	var safe strings.Builder
	for line := range strings.Lines(text) {
		if key, _ := awsconfig.KeyOf(line); key != "azure_default_password" {
			safe.WriteString(line)
		}
	}
	file, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return "Earlier backup kept: " + backup, nil
	}
	if err != nil {
		return "", err
	}
	_, err = file.WriteString(safe.String())
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	return "Backup: " + backup, nil
}

// replaceFile keeps a symbolic link and the mode of its target.
func replaceFile(path, text string) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	return atomicfile.Write(target, []byte(text), info.Mode().Perm())
}

// Run edits the AWS files and returns a report without any secret in it.
func Run(options Options) ([]string, error) {
	if npxFolder.MatchString(options.BinaryPath) {
		return nil, usererr.New("Install entraws first, then run entraws setup. See https://github.com/itsthangtran/entraws#install")
	}
	home, err := usablePath(options.Home, runnableHome)
	if err != nil {
		return nil, err
	}
	before, err := readFile(options.ConfigFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, usererr.New("%s does not exist.", options.ConfigFile)
	}
	if err != nil {
		return nil, err
	}
	config := migrateConfig(before, launcherPath(home))
	var migrated []string
	for _, profile := range config.profiles {
		if profile.state == changed || profile.state == unchanged {
			migrated = append(migrated, profile.name)
		}
	}
	keysBefore, err := readFile(options.CredentialsFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	keys := removeTemporaryKeys(keysBefore, migrated)
	report := describe(options, config, keys)
	if options.DryRun {
		return report, nil
	}

	if len(migrated) > 0 {
		if err := writeLauncher(home, options.BinaryPath); err != nil {
			return nil, err
		}
	}
	if config.text != before {
		line, err := backUp(options.ConfigFile, before)
		if err != nil {
			return nil, err
		}
		report = append(report, line)
		if err := replaceFile(options.ConfigFile, config.text); err != nil {
			return nil, err
		}
	}
	if keys.text != keysBefore {
		if err := replaceFile(options.CredentialsFile, keys.text); err != nil {
			return nil, usererr.Wrap(err, "%s is updated, but %s is not: %s\nIts keys win over entraws. Fix the problem, then run entraws setup again.",
				options.ConfigFile, options.CredentialsFile, err)
		}
	}
	return report, nil
}

func describe(options Options, config migration, keys keyRemoval) []string {
	var report []string
	messages := map[profileState]string{
		changed:   "now uses entraws",
		unchanged: "already uses entraws",
		foreign:   "left alone, it has another credential_process",
		unsafe:    "skipped, use letters, digits and _ . @ - only in the name",
	}
	removed := "removed"
	if options.DryRun {
		report = append(report, "Dry run: nothing is written.")
		messages[changed] = "would use entraws"
		removed = "would remove"
	}
	if len(config.profiles) == 0 {
		report = append(report, "No aws-azure-login profile in "+options.ConfigFile+".")
	}
	for _, profile := range config.profiles {
		line := profile.name + ": " + messages[profile.state]
		if slices.Contains(keys.removed, profile.name) {
			line += "; " + removed + " its temporary keys from " + options.CredentialsFile
		}
		if slices.Contains(keys.kept, profile.name) {
			line += "; " + profile.name + " still uses the keys in " + options.CredentialsFile + "; they win over entraws"
		}
		report = append(report, line)
	}
	if config.hasPassword {
		report = append(report, "Warning: "+options.ConfigFile+" contains azure_default_password. entraws never reads it; delete it.")
	}
	return report
}
