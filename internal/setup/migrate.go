package setup

import (
	"regexp"
	"slices"
	"strings"

	"github.com/itsthangtran/entraws/internal/awsconfig"
)

type profileState int

const (
	changed profileState = iota
	unchanged
	// foreign means that another program provides the keys.
	foreign
	// unsafe means that the name could change the meaning of the command line.
	unsafe
)

type migratedProfile struct {
	name  string
	state profileState
}

type migration struct {
	text        string
	profiles    []migratedProfile
	hasPassword bool
}

var (
	// Matches the lines of every earlier version.
	entrawsCommand = regexp.MustCompile(`\bentraws\b.* credentials --profile `)
	temporaryKey   = regexp.MustCompile(`^aws_(access_key_id|secret_access_key|session_token|security_token|expiration)$`)
)

func profileName(header string) string {
	if header == "default" {
		return header
	}
	name, _ := strings.CutPrefix(header, "profile ")
	if name == header {
		return ""
	}
	return name
}

func has(section *awsconfig.Section, key string) bool {
	value, _ := section.Find(key)
	return value != ""
}

func setCredentialProcess(section *awsconfig.Section, value string) profileState {
	wanted := "credential_process = " + value
	if current, found := section.Find("credential_process"); found {
		if current == value {
			return unchanged
		}
		if !entrawsCommand.MatchString(current) {
			return foreign
		}
		index := slices.IndexFunc(section.Lines, func(line string) bool {
			key, _ := awsconfig.KeyOf(line)
			return key == "credential_process"
		})
		section.Lines[index] = wanted + awsconfig.LineEnding(section.Lines[index])
		return changed
	}
	end := section.EndOfKeys()
	if ending := awsconfig.LineEnding(section.Lines[end-1]); ending != "" {
		section.Lines = slices.Insert(section.Lines, end, wanted+ending)
		return changed
	}
	// The last line of the file has no line ending, and the new last line gets none.
	separator := awsconfig.LineEnding(section.Lines[0])
	if separator == "" {
		separator = "\n"
	}
	section.Lines[end-1] += separator
	section.Lines = append(section.Lines, wanted)
	return changed
}

// holdsPassword also finds an indented line, which some tools read as a key.
func holdsPassword(line string) bool {
	key, _ := awsconfig.KeyOf(awsconfig.Trim(line))
	return key == "azure_default_password"
}

func migrateConfig(text, launcher string) migration {
	sections := awsconfig.SplitSections(text)
	var result migration
	for _, section := range sections {
		result.hasPassword = result.hasPassword || slices.ContainsFunc(section.Lines, holdsPassword)
		name := profileName(section.Header)
		if name == "" || !has(section, "azure_tenant_id") || !has(section, "azure_app_id_uri") {
			continue
		}
		state := unsafe
		if awsconfig.IsSafeProfileName(name) {
			state = setCredentialProcess(section, launcher+" credentials --profile "+name)
		}
		// A profile can have several sections. The last one counts.
		index := slices.IndexFunc(result.profiles, func(p migratedProfile) bool { return p.name == name })
		if index < 0 {
			result.profiles = append(result.profiles, migratedProfile{name, state})
		} else {
			result.profiles[index].state = state
		}
	}
	result.text = awsconfig.JoinSections(sections)
	return result
}

type keyRemoval struct {
	text string
	// removed and kept hold profile names.
	removed []string
	kept    []string
}

func removeTemporaryKeys(text string, migrated []string) keyRemoval {
	sections := awsconfig.SplitSections(text)
	var result keyRemoval
	for _, section := range sections {
		name := section.Header
		if !slices.Contains(migrated, name) {
			continue
		}
		if !has(section, "aws_session_token") {
			if has(section, "aws_access_key_id") {
				result.kept = append(result.kept, name)
			}
			continue
		}
		result.removed = append(result.removed, name)
		section.Lines = slices.DeleteFunc(section.Lines, func(line string) bool {
			key, _ := awsconfig.KeyOf(line)
			return temporaryKey.MatchString(key)
		})
		if slices.ContainsFunc(section.Lines, func(line string) bool { _, ok := awsconfig.KeyOf(line); return ok }) {
			continue
		}
		// Nothing is left but comments, so the header goes too.
		section.Lines = section.Lines[1:]
		for len(section.Lines) > 0 && awsconfig.Trim(section.Lines[0]) == "" {
			section.Lines = section.Lines[1:]
		}
	}
	result.text = awsconfig.JoinSections(sections)
	return result
}
