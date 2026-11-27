// Command mudra is a small file integrity monitor.
//
//	mudra init  [flags] DIR      build a SHA-256 baseline
//	mudra check [flags] [DIR]    compare DIR against the baseline
//	mudra watch [flags] [DIR]    re-check on an interval
//
// Exit codes: 0 no drift, 1 drift detected, 2 usage or I/O error.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/Linuxboii/mudra/internal/fim"
)

const version = "1.0.0"

const defaultBaseline = ".mudra.json"

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

type ui struct {
	out   io.Writer
	color bool
}

func (u ui) c(code, s string) string {
	if !u.color {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

func colorWanted(noColor bool) bool {
	if noColor || os.Getenv("NO_COLOR") != "" {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `mudra %s - file integrity monitor

Usage:
  mudra init  [-b FILE] [-ignore GLOB]... [-ignore-file FILE] [-force] DIR
  mudra check [-b FILE] [-json] [-no-color] [DIR]
  mudra watch [-b FILE] [-interval 30s] [-count N] [-json] [-no-color] [DIR]
  mudra version

The baseline defaults to DIR/%s. Exit code is 1 when drift is found.
Run "mudra <command> -h" for command flags.
`, version, defaultBaseline)
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "init":
		return cmdInit(args[1:], stdout, stderr)
	case "check":
		return cmdCheck(args[1:], stdout, stderr, false)
	case "watch":
		return cmdCheck(args[1:], stdout, stderr, true)
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "mudra", version)
		return 0
	case "help", "-h", "-help", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "mudra: unknown command %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

// parseInterspersed lets flags appear after positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var ignores multiFlag
	baseline := fs.String("b", "", "baseline file (default DIR/"+defaultBaseline+")")
	ignoreFile := fs.String("ignore-file", "", "file with ignore globs, one per line")
	force := fs.Bool("force", false, "overwrite an existing baseline")
	workers := fs.Int("workers", 0, "parallel hashing workers (default: CPU count)")
	fs.Var(&ignores, "ignore", "glob to ignore (repeatable), e.g. '*.log' or 'cache/'")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "mudra init: exactly one DIR is required")
		return 2
	}
	dir := pos[0]
	bpath := *baseline
	if bpath == "" {
		bpath = filepath.Join(dir, defaultBaseline)
	}
	if _, err := os.Stat(bpath); err == nil && !*force {
		fmt.Fprintf(stderr, "mudra: %s exists; use -force to overwrite\n", bpath)
		return 2
	}

	m, err := fim.NewMatcher(append([]string{".git/"}, ignores...))
	if err != nil {
		fmt.Fprintln(stderr, "mudra:", err)
		return 2
	}
	if *ignoreFile != "" {
		if err := m.LoadFile(*ignoreFile); err != nil {
			fmt.Fprintln(stderr, "mudra:", err)
			return 2
		}
	}
	start := time.Now()
	b, errs, err := fim.Build(dir, fim.Options{Ignore: m, Workers: *workers,
		Exclude: []string{bpath, bpath + ".tmp"}})
	if err != nil {
		fmt.Fprintln(stderr, "mudra:", err)
		return 2
	}
	if err := b.Save(bpath); err != nil {
		fmt.Fprintln(stderr, "mudra:", err)
		return 2
	}
	for _, e := range errs {
		fmt.Fprintf(stderr, "warning: %s: %s\n", e.Path, e.Err)
	}
	fmt.Fprintf(stdout, "baseline written: %s (%d files, %s)\n", bpath, len(b.Files),
		time.Since(start).Round(time.Millisecond))
	return 0
}

func cmdCheck(args []string, stdout, stderr io.Writer, watch bool) int {
	name := "check"
	if watch {
		name = "watch"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseline := fs.String("b", "", "baseline file (default DIR/"+defaultBaseline+")")
	asJSON := fs.Bool("json", false, "JSON output (one object per check in watch mode)")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	workers := fs.Int("workers", 0, "parallel hashing workers (default: CPU count)")
	var interval *time.Duration
	var count *int
	if watch {
		interval = fs.Duration("interval", 30*time.Second, "time between checks")
		count = fs.Int("count", 0, "stop after N checks (0 = run until interrupted)")
	}
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) > 1 {
		fmt.Fprintf(stderr, "mudra %s: at most one DIR\n", name)
		return 2
	}
	dir := ""
	if len(pos) == 1 {
		dir = pos[0]
	}
	bpath := *baseline
	if bpath == "" {
		if dir == "" {
			dir = "."
		}
		bpath = filepath.Join(dir, defaultBaseline)
	}
	b, err := fim.Load(bpath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "mudra: no baseline at %s (run init first)\n", bpath)
		} else {
			fmt.Fprintln(stderr, "mudra:", err)
		}
		return 2
	}
	if dir == "" {
		dir = b.Root
	}
	m, err := fim.NewMatcher(b.Ignore)
	if err != nil {
		fmt.Fprintln(stderr, "mudra:", err)
		return 2
	}
	u := ui{out: stdout, color: !*asJSON && colorWanted(*noColor)}
	opt := fim.Options{Ignore: m, Workers: *workers, Exclude: []string{bpath, bpath + ".tmp"}}

	checkOnce := func() (*fim.Report, error) {
		cur, errs, err := fim.Scan(dir, opt)
		if err != nil {
			return nil, err
		}
		rep := fim.Compare(b, cur, errs)
		if abs, err := filepath.Abs(dir); err == nil {
			rep.Root = abs
		}
		return rep, nil
	}

	if !watch {
		rep, err := checkOnce()
		if err != nil {
			fmt.Fprintln(stderr, "mudra:", err)
			return 2
		}
		emit(u, rep, *asJSON)
		if rep.Drift() {
			return 1
		}
		return 0
	}

	if *interval <= 0 {
		fmt.Fprintln(stderr, "mudra watch: -interval must be positive")
		return 2
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	if !*asJSON {
		fmt.Fprintf(stdout, "watching %s every %s (baseline %s); Ctrl-C to stop\n",
			dir, *interval, bpath)
	}
	drift := false
	last := ""
	for n := 1; ; n++ {
		rep, err := checkOnce()
		if err != nil {
			fmt.Fprintln(stderr, "mudra:", err)
		} else {
			fp := rep.Fingerprint()
			if rep.Drift() {
				drift = true
			}
			// Only print when the state differs from the previous check.
			if fp != last || n == 1 {
				if !*asJSON {
					fmt.Fprintf(stdout, "\n[%s] check #%d\n", time.Now().Format("2006-01-02 15:04:05"), n)
				}
				emit(u, rep, *asJSON)
				last = fp
			}
		}
		if *count > 0 && n >= *count {
			break
		}
		select {
		case <-sig:
			if drift {
				return 1
			}
			return 0
		case <-time.After(*interval):
		}
	}
	if drift {
		return 1
	}
	return 0
}

func emit(u ui, rep *fim.Report, asJSON bool) {
	if asJSON {
		enc := json.NewEncoder(u.out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return
	}
	w := u.out
	for _, e := range rep.Errors {
		fmt.Fprintln(w, u.c("33", "  ? unreadable   "+e.Path+": "+e.Err))
	}
	for _, c := range rep.Added {
		fmt.Fprintf(w, "  %s %-12s %s  (%s)\n", u.c("32", "+"), "added", c.Path, size(c.New.Size))
	}
	for _, c := range rep.Removed {
		fmt.Fprintf(w, "  %s %-12s %s\n", u.c("31;1", "-"), "removed", c.Path)
	}
	for _, c := range rep.Modified {
		fmt.Fprintf(w, "  %s %-12s %s  (%s -> %s, sha256 %s -> %s)\n", u.c("33;1", "~"), "modified",
			c.Path, size(c.Old.Size), size(c.New.Size), short(c.Old.SHA256), short(c.New.SHA256))
	}
	for _, c := range rep.Perms {
		fmt.Fprintf(w, "  %s %-12s %s  (%s -> %s)\n", u.c("35", "!"), "permissions",
			c.Path, c.Old.Mode, c.New.Mode)
	}
	summary := fmt.Sprintf("%d files checked: %d added, %d removed, %d modified, %d permission changes",
		rep.Files, len(rep.Added), len(rep.Removed), len(rep.Modified), len(rep.Perms))
	if rep.Drift() {
		fmt.Fprintln(w, u.c("31;1", "DRIFT")+"  "+summary)
	} else {
		fmt.Fprintln(w, u.c("32;1", "OK")+"     "+summary)
	}
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
