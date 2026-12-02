// Command limbus-token finds the CDN token of the latest update of Limbus
// Company and keeps a status file up to date with it.
//
//	limbus-token latest [--json]
//	limbus-token update --status FILE [--json]
//
// Exit codes: 0 success (an update with nothing new, or with a version that
// is not ready yet, is a success), 1 a wrong command line or a finding (no
// token, a token the CDN does not have), 2 a failure of the network or of a
// file.
//
// When a usual way fails and another one works (the version API fails, the
// file with the token has another name), the command succeeds and says so:
// as a line "limbus-token: warning: ..." on stderr, or as "warning" in the
// JSON.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tool-jx3/limbus-token/internal/update"
)

const usage = `Usage:
  limbus-token latest [--json]
      print the verified token of the newest version on APKPure
  limbus-token update --status FILE [--json]
      bring the status file up to date; FILE need not exist

Flags of both commands:
  --json             print one line of JSON
  --timeout D        give up after this long (default 5m)
  --package NAME     Android package name of the game
  --api-url URL      version API of APKPure, up to "package_name="
  --pack NAME        the APK inside the XAPK that holds the game data
  --entry NAME       the file in it that holds the download URLs
  --verify-url URL   a file of every update on the official CDN, with {token}
  --latest-url URL   where APKPure leads to the newest package, with {package};
                     used when the version API fails ("": never)

Exit codes: 0 success, 1 wrong usage or nothing valid found, 2 network or file failure.
`

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, update.Defaults()))
}

// usageError is a wrong command line.
type usageError string

func (e usageError) Error() string { return string(e) }

// run runs the command line args with cfg as the defaults of its flags and
// returns the exit code.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, cfg update.Config) int {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, usage)
		return 0
	}
	err := command(ctx, args, stdout, stderr, cfg)
	if err == nil {
		return 0
	}
	// One line, without the marker of a finding.
	msg := strings.Join(strings.Fields(strings.TrimPrefix(err.Error(), update.ErrFinding.Error()+": ")), " ")
	fmt.Fprintln(stderr, "limbus-token: "+msg)
	var ue usageError
	if errors.As(err, &ue) || errors.Is(err, update.ErrFinding) {
		return 1
	}
	return 2
}

func command(ctx context.Context, args []string, stdout, stderr io.Writer, cfg update.Config) error {
	if len(args) == 0 {
		return usageError("no command: want latest or update (see --help)")
	}
	name := args[0]
	if name != "latest" && name != "update" {
		return usageError(fmt.Sprintf("unknown command %q: want latest or update (see --help)", name))
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "")
	timeout := flags.Duration("timeout", 5*time.Minute, "")
	flags.StringVar(&cfg.Package, "package", cfg.Package, "")
	flags.StringVar(&cfg.APIURL, "api-url", cfg.APIURL, "")
	flags.StringVar(&cfg.Pack, "pack", cfg.Pack, "")
	flags.StringVar(&cfg.Entry, "entry", cfg.Entry, "")
	flags.StringVar(&cfg.VerifyTemplate, "verify-url", cfg.VerifyTemplate, "")
	flags.StringVar(&cfg.LatestURL, "latest-url", cfg.LatestURL, "")
	var statusPath string
	if name == "update" {
		flags.StringVar(&statusPath, "status", "", "")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return usageError(name + ": " + err.Error())
	}
	if flags.NArg() > 0 {
		return usageError(fmt.Sprintf("%s: unexpected argument %q", name, flags.Arg(0)))
	}
	if name == "update" && statusPath == "" {
		return usageError("update: --status FILE is required")
	}
	if !strings.Contains(cfg.VerifyTemplate, "{token}") {
		// Such a URL would answer the same for every token.
		return usageError(name + ": --verify-url must have {token} where the token goes")
	}
	if cfg.LatestURL != "" && !strings.Contains(cfg.LatestURL, "{package}") {
		return usageError(name + ": --latest-url must have {package} where the package name goes")
	}
	if *timeout <= 0 {
		return usageError(name + ": --timeout must be positive")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	if name == "latest" {
		found, err := update.Latest(ctx, cfg)
		if err != nil {
			return err
		}
		out := latestOutput{
			Token: found.Tokens.Token, FToken: found.Tokens.FToken,
			CreatedAt: found.Version.Date.UTC().Format("2006-01-02 15:04:05"),
			Version:   found.Version.Name, VersionCode: found.Version.Code,
		}
		if !found.FileModified.IsZero() {
			out.FileModified = found.FileModified.UTC().Format(time.RFC3339)
		}
		out.Via, out.Entry, out.Warning = found.Via, found.Entry, found.Warning
		if *asJSON {
			return printJSON(stdout, out)
		}
		warn(stderr, found.Warning)
		_, err = fmt.Fprintln(stdout, describe(out.Token, out.CreatedAt, out.Version, out.VersionCode))
		return err
	}

	res, err := update.Update(ctx, cfg, statusPath)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(stdout, res)
	}
	warn(stderr, res.Warning)
	state := "unchanged: "
	switch {
	case res.Pending != "":
		_, err = fmt.Fprintln(stdout, "pending: "+strings.Join(strings.Fields(res.Pending), " "))
		return err
	case res.Changed:
		state = "changed: "
	case res.Written:
		state = "source updated: "
	}
	_, err = fmt.Fprintln(stdout, state+describe(res.Token, res.CreatedAt, res.Version, res.VersionCode))
	return err
}

// latestOutput is what "latest --json" prints.
type latestOutput struct {
	Token        string `json:"token"`
	FToken       string `json:"f_token,omitempty"`
	CreatedAt    string `json:"created_at"`
	Version      string `json:"version"`
	VersionCode  int    `json:"version_code"`
	FileModified string `json:"file_modified,omitempty"`
	Via          string `json:"via,omitempty"`
	Entry        string `json:"entry,omitempty"`
	Warning      string `json:"warning,omitempty"`
}

// warn prints a warning as one line, if there is one.
func warn(stderr io.Writer, warning string) {
	if warning != "" {
		fmt.Fprintln(stderr, "limbus-token: warning: "+strings.Join(strings.Fields(warning), " "))
	}
}

func describe(token, createdAt, version string, code int) string {
	return fmt.Sprintf("%s (%s) from APKPure %s (%d)", token, createdAt, version, code)
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
