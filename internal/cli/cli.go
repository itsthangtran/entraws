// Package cli is the command line of entraws.
package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/browser"
	"github.com/itsthangtran/entraws/internal/secret"
	"github.com/itsthangtran/entraws/internal/setup"
	"github.com/itsthangtran/entraws/internal/signin"
	"github.com/itsthangtran/entraws/internal/sts"
	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	exitError       = 1
	exitUsage       = 2
	exitInterrupted = 130
)

const usage = `Usage: entraws <command> [options]

Commands:
  login         Sign in through your browser
  credentials   Print AWS keys for credential_process
  setup         Switch aws-azure-login profiles to entraws

Options:
  --profile   AWS profile name (default: AWS_PROFILE, then "default")
  --dry-run   With setup: show the changes, write nothing
  --version   Print the version
  --help      Print this help
`

// version is set by the linker in a release build.
var version string

func versionText() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && strings.HasPrefix(info.Main.Version, "v") {
		return info.Main.Version[1:]
	}
	return "dev"
}

type arguments struct {
	positionals []string
	profile     string
	dryRun      bool
	version     bool
	help        bool
	// auto and after are for the background worker only.
	auto  bool
	after string
}

func parse(args []string) (arguments, error) {
	var parsed arguments
	flags := flag.NewFlagSet("entraws", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&parsed.profile, "profile", cmp.Or(os.Getenv("AWS_PROFILE"), "default"), "")
	flags.BoolVar(&parsed.dryRun, "dry-run", false, "")
	flags.BoolVar(&parsed.version, "version", false, "")
	flags.BoolVar(&parsed.help, "help", false, "")
	flags.BoolVar(&parsed.auto, "auto", false, "")
	flags.StringVar(&parsed.after, "after", signin.NoFailure, "")

	// Everything after "--" is an argument.
	var literal []string
	if end := slices.Index(args, "--"); end >= 0 {
		args, literal = args[:end], args[end+1:]
	}
	// flag stops at the first argument, and options may follow the command.
	for {
		if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
			return parsed, errors.New("unknown option: -h")
		} else if err != nil {
			return parsed, err
		}
		if flags.NArg() == 0 {
			break
		}
		parsed.positionals = append(parsed.positionals, flags.Arg(0))
		args = flags.Args()[1:]
	}
	parsed.positionals = append(parsed.positionals, literal...)
	return parsed, nil
}

type app struct {
	stdout io.Writer
	stderr io.Writer
}

// Run returns the exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	a := app{stdout, stderr}
	parsed, err := parse(args)
	if err != nil {
		return a.usageError(err.Error())
	}
	if parsed.version {
		a.print(a.stdout, versionText()+"\n")
		return 0
	}
	if parsed.help || len(parsed.positionals) == 0 {
		a.print(a.stdout, usage)
		return 0
	}
	if len(parsed.positionals) > 1 {
		return a.usageError("Unexpected argument: " + parsed.positionals[1])
	}
	switch command := parsed.positionals[0]; command {
	case "login":
		if parsed.auto {
			return a.withProfile(parsed, a.renew)
		}
		return a.withProfile(parsed, a.login)
	case "credentials":
		return a.withProfile(parsed, a.credentials)
	case "setup":
		return a.setup(parsed.dryRun)
	default:
		return a.usageError("Unknown command: " + command)
	}
}

// print ignores errors, because nobody is left to read about them.
func (a app) print(to io.Writer, text string) { _, _ = io.WriteString(to, text) }

func (a app) usageError(message string) int {
	a.print(a.stderr, message+"\n\n"+usage)
	return exitUsage
}

// fail shows one line for an error that entraws did not expect.
func (a app) fail(err error) int {
	message := "entraws failed: " + strings.ReplaceAll(err.Error(), "\n", " ")
	if shown, ok := errors.AsType[*usererr.Error](err); ok {
		message = shown.Error()
	}
	a.print(a.stderr, message+"\n")
	return exitError
}

func (a app) withProfile(parsed arguments, run func(awsconfig.Profile, string, arguments) int) int {
	profile, err := awsconfig.ReadProfile(parsed.profile, os.Getenv)
	if err != nil {
		return a.fail(err)
	}
	home, err := awsconfig.HomeDir()
	if err != nil {
		return a.fail(err)
	}
	return run(profile, filepath.Join(home, ".entraws"), parsed)
}

func signInDeps(dir string) signin.Deps {
	store := secret.New(dir)
	return signin.Deps{
		Dir:         dir,
		OverSSH:     os.Getenv("SSH_CONNECTION") != "",
		CaptureSAML: browser.CaptureSAML,
		AssumeRole:  sts.AssumeRole,
		GetSecret:   store.Get,
		SetSecret:   store.Set,
	}
}

// untilInterrupted returns a context that ends with Ctrl+C. The caller must stop only
// after its cleanup, so that a second Ctrl+C cannot leave a browser behind.
func untilInterrupted() (ctx context.Context, stop context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

func (a app) login(profile awsconfig.Profile, dir string, _ arguments) int {
	ctx, stop := untilInterrupted()
	defer stop()
	signedIn, err := signInDeps(dir).SignIn(ctx, profile)
	if err != nil && ctx.Err() != nil {
		return exitInterrupted
	}
	if err != nil {
		return a.fail(err)
	}
	until := signedIn.Expiration
	if expiration, err := time.Parse(time.RFC3339, until); err == nil {
		until = expiration.Local().Format("2006-01-02 15:04 MST")
	}
	a.print(a.stderr, fmt.Sprintf("Signed in to %s until %s\n", signedIn.RoleARN, until))
	return 0
}

// renew is the background worker. It leaves its error for the AWS command that waits.
func (a app) renew(profile awsconfig.Profile, dir string, parsed arguments) int {
	ctx, stop := untilInterrupted()
	defer stop()
	renewed, err := signInDeps(dir).Renew(ctx, profile, parsed.after)
	if err != nil {
		return a.fail(err)
	}
	if !renewed {
		return exitError
	}
	return 0
}

func (a app) credentials(profile awsconfig.Profile, dir string, _ arguments) int {
	text, err := signin.CommandDeps{
		Dir:       dir,
		GetSecret: secret.New(dir).Get,
		StartWorker: func(afterFailureID string) error {
			return startWorker(profile.Name, afterFailureID)
		},
	}.Credentials(context.Background(), profile)
	if err != nil {
		return a.fail(err)
	}
	a.print(a.stdout, text+"\n")
	return 0
}

func (a app) setup(dryRun bool) int {
	options, err := setupOptions(dryRun)
	if err != nil {
		return a.fail(err)
	}
	report, err := setup.Run(options)
	if err != nil {
		return a.fail(err)
	}
	a.print(a.stdout, strings.Join(report, "\n")+"\n")
	return 0
}

func setupOptions(dryRun bool) (setup.Options, error) {
	home, homeErr := awsconfig.HomeDir()
	binaryPath, binaryErr := setup.InstalledPath()
	configFile, configErr := awsconfig.ConfigPath(os.Getenv)
	credentialsFile, credentialsErr := awsconfig.CredentialsPath(os.Getenv)
	return setup.Options{
		Home:            home,
		BinaryPath:      binaryPath,
		ConfigFile:      configFile,
		CredentialsFile: credentialsFile,
		DryRun:          dryRun,
	}, errors.Join(homeErr, binaryErr, configErr, credentialsErr)
}
