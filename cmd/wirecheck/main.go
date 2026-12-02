// Command wirecheck reports changes to the JSON wire format of Go types
// between two versions of the code.
//
// Usage:
//
//	wirecheck diff [flags] [packages]    compare against a git revision or directory
//	wirecheck schema [flags] [packages]  print the extracted JSON schema
//	wirecheck version
//
// Examples:
//
//	wirecheck diff ./api/...                    # working tree vs HEAD
//	wirecheck diff -base origin/main ./...      # in CI
//	wirecheck diff -old ../v1 -type User ./api
//
// Exit status is 0 when no change reaches -fail-on, 1 when one does,
// and 2 on errors.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/manoj-2003/go-wirecheck"
	"github.com/manoj-2003/go-wirecheck/internal/gitref"
)

const usage = `wirecheck reports changes to the JSON wire format of Go types.

Usage:
  wirecheck diff [flags] [packages]    compare against a git revision or directory
  wirecheck schema [flags] [packages]  print the extracted JSON schema
  wirecheck version

Run "wirecheck <command> -h" for the flags of a command.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "diff":
		return runDiff(args[1:], stdout, stderr)
	case "schema":
		return runSchema(args[1:], stdout, stderr)
	case "version":
		fmt.Fprintln(stdout, version())
		return 0
	case "-h", "-help", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "wirecheck: unknown command %q\n\n%s", args[0], usage)
	return 2
}

// listFlag collects repeated or comma-separated values.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for s := range strings.SplitSeq(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

func runDiff(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "HEAD", "git revision holding the old version")
	oldDir := fs.String("old", "", "directory holding the old version (instead of -base)")
	dir := fs.String("dir", ".", "directory holding the new version")
	format := fs.String("format", "text", "output format: text or json")
	colorMode := fs.String("color", "auto", "color text output: auto (when writing to a terminal and NO_COLOR is unset), always or never")
	failOn := fs.String("fail-on", "breaking", "exit 1 at this severity or above: breaking, potential, warning, info or never")
	var typeNames listFlag
	fs.Var(&typeNames, "type", "check only these types (repeatable or comma-separated), e.g. User or api.User")
	endpoints := fs.Bool("endpoints", true, "detect HTTP endpoints and check their request and response bodies")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: wirecheck diff [flags] [packages]\n\nCompares the JSON wire format of the packages (default ./...) in -dir\nagainst the same packages at -base or in -old.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *format != "text" && *format != "json" {
		fmt.Fprintf(stderr, "wirecheck: unknown -format %q\n", *format)
		return 2
	}
	color, err := useColor(*colorMode, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "wirecheck: %v\n", err)
		return 2
	}
	threshold, never := wirecheck.Severity(0), *failOn == "never"
	if !never {
		var err error
		if threshold, err = wirecheck.ParseSeverity(*failOn); err != nil {
			fmt.Fprintf(stderr, "wirecheck: -fail-on: %v\n", err)
			return 2
		}
	}

	oldPath, oldDesc := *oldDir, *oldDir
	if oldPath == "" {
		path, cleanup, err := gitref.Checkout(*dir, *base)
		if err != nil {
			fmt.Fprintf(stderr, "wirecheck: %v\n", err)
			return 2
		}
		defer cleanup()
		oldPath, oldDesc = path, "revision "+*base
	}
	if !hasGoModule(oldPath) {
		fmt.Fprintf(stderr, "wirecheck: old version (%s) has no go.mod at or above this directory; nothing to compare against\n", oldDesc)
		return 2
	}

	patterns := fs.Args()
	oldSchema, err := wirecheck.Extract(wirecheck.Config{Dir: oldPath, Patterns: patterns, Types: typeNames, SkipEndpoints: !*endpoints})
	if err != nil {
		fmt.Fprintf(stderr, "wirecheck: old version: %v\n", err)
		return 2
	}
	newSchema, err := wirecheck.Extract(wirecheck.Config{Dir: *dir, Patterns: patterns, Types: typeNames, SkipEndpoints: !*endpoints})
	if err != nil {
		fmt.Fprintf(stderr, "wirecheck: new version: %v\n", err)
		return 2
	}

	changes := wirecheck.Diff(oldSchema, newSchema)
	if *format == "json" {
		err = wirecheck.WriteJSON(stdout, changes)
	} else {
		err = wirecheck.WriteText(stdout, changes, wirecheck.TextOptions{Color: color})
	}
	if err != nil {
		fmt.Fprintf(stderr, "wirecheck: %v\n", err)
		return 2
	}
	if worst, ok := wirecheck.Worst(changes); ok && !never && worst >= threshold {
		return 1
	}
	return 0
}

func runSchema(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", ".", "directory to load packages from")
	var typeNames listFlag
	fs.Var(&typeNames, "type", "include only these types (repeatable or comma-separated)")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: wirecheck schema [flags] [packages]\n\nPrints the JSON wire schema extracted from the packages (default ./...).\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	s, err := wirecheck.Extract(wirecheck.Config{Dir: *dir, Patterns: fs.Args(), Types: typeNames})
	if err != nil {
		fmt.Fprintf(stderr, "wirecheck: %v\n", err)
		return 2
	}
	if err := writeIndented(stdout, s); err != nil {
		fmt.Fprintf(stderr, "wirecheck: %v\n", err)
		return 2
	}
	return 0
}

// useColor decides whether to color output written to w.
// See https://no-color.org for NO_COLOR.
func useColor(mode string, w io.Writer) (bool, error) {
	switch mode {
	case "always":
		return true, nil
	case "never":
		return false, nil
	case "auto":
		if _, set := os.LookupEnv("NO_COLOR"); set || os.Getenv("TERM") == "dumb" {
			return false, nil
		}
		f, ok := w.(*os.File)
		return ok && enableANSI(f), nil
	}
	return false, fmt.Errorf("unknown -color %q (want auto, always or never)", mode)
}

// hasGoModule reports whether dir or one of its parents contains go.mod.
func hasGoModule(dir string) bool {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func writeIndented(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return "wirecheck " + info.Main.Version
	}
	return "wirecheck (devel)"
}
