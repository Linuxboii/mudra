// Package fim builds SHA-256 baselines of a directory tree and compares the
// current state of the tree against them.
package fim

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"
)

// FormatVersion is the baseline file format version.
const FormatVersion = 1

// Entry describes one file in a baseline.
type Entry struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
	// Link is set for symbolic links (which are not followed); SHA256 is then
	// the hash of the link target string.
	Link string `json:"link,omitempty"`
}

// Baseline is the on-disk snapshot.
type Baseline struct {
	Version   int              `json:"version"`
	Root      string           `json:"root"`
	Created   time.Time        `json:"created"`
	Algorithm string           `json:"algorithm"`
	Ignore    []string         `json:"ignore,omitempty"`
	Files     map[string]Entry `json:"files"`
}

// ScanError records a file that could not be read.
type ScanError struct {
	Path string `json:"path"`
	Err  string `json:"error"`
}

// Options control a scan.
type Options struct {
	Ignore  *Matcher
	Workers int
	// Exclude holds absolute paths that are always skipped (e.g. the baseline
	// file itself when it lives inside the tree).
	Exclude []string
}

// Scan walks root and hashes every regular file and symlink.
func Scan(root string, opt Options) (map[string]Entry, []ScanError, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a directory", root)
	}
	exclude := map[string]bool{}
	for _, e := range opt.Exclude {
		if a, err := filepath.Abs(e); err == nil {
			exclude[filepath.Clean(a)] = true
		}
	}

	type job struct {
		abs, rel string
		info     fs.FileInfo
	}
	type result struct {
		rel   string
		entry Entry
		err   error
	}
	jobs := make(chan job)
	results := make(chan result)
	workers := opt.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				e, err := hashEntry(j.abs, j.info)
				results <- result{j.rel, e, err}
			}
		}()
	}

	var walkErrs []ScanError
	go func() {
		defer close(jobs)
		_ = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, werr error) error {
			rel, _ := filepath.Rel(absRoot, p)
			rel = filepath.ToSlash(rel)
			if werr != nil {
				if rel != "." {
					walkErrs = append(walkErrs, ScanError{rel, werr.Error()})
				}
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if rel == "." {
				return nil
			}
			if exclude[filepath.Clean(p)] {
				return nil
			}
			if opt.Ignore.Ignored(rel, d.IsDir()) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				walkErrs = append(walkErrs, ScanError{rel, err.Error()})
				return nil
			}
			if !fi.Mode().IsRegular() && fi.Mode()&fs.ModeSymlink == 0 {
				return nil // sockets, devices, pipes
			}
			jobs <- job{p, rel, fi}
			return nil
		})
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	files := map[string]Entry{}
	var errs []ScanError
	for r := range results {
		if r.err != nil {
			errs = append(errs, ScanError{r.rel, r.err.Error()})
			continue
		}
		files[r.rel] = r.entry
	}
	// walkErrs is only written by the walker goroutine, which has finished
	// because jobs was closed before results could close.
	errs = append(errs, walkErrs...)
	sort.Slice(errs, func(i, j int) bool { return errs[i].Path < errs[j].Path })
	return files, errs, nil
}

func hashEntry(p string, fi fs.FileInfo) (Entry, error) {
	e := Entry{Mode: fi.Mode().String(), Size: fi.Size()}
	if fi.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return e, err
		}
		sum := sha256.Sum256([]byte(target))
		e.SHA256 = hex.EncodeToString(sum[:])
		e.Link = target
		return e, nil
	}
	f, err := os.Open(p)
	if err != nil {
		return e, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return e, err
	}
	e.Size = n
	e.SHA256 = hex.EncodeToString(h.Sum(nil))
	return e, nil
}

// Build scans root and returns a new baseline.
func Build(root string, opt Options) (*Baseline, []ScanError, error) {
	files, errs, err := Scan(root, opt)
	if err != nil {
		return nil, nil, err
	}
	abs, _ := filepath.Abs(root)
	return &Baseline{
		Version:   FormatVersion,
		Root:      abs,
		Created:   time.Now().UTC().Truncate(time.Second),
		Algorithm: "sha256",
		Ignore:    opt.Ignore.Patterns(),
		Files:     files,
	}, errs, nil
}

// Save writes the baseline as indented JSON (atomically via a temp file).
func (b *Baseline) Save(name string) error {
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// Load reads a baseline file.
func Load(name string) (*Baseline, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var b Baseline
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("%s: invalid baseline: %w", name, err)
	}
	if b.Version != FormatVersion {
		return nil, fmt.Errorf("%s: unsupported baseline version %d", name, b.Version)
	}
	if b.Algorithm != "sha256" {
		return nil, fmt.Errorf("%s: unsupported algorithm %q", name, b.Algorithm)
	}
	if b.Files == nil {
		return nil, errors.New("baseline has no files section")
	}
	return &b, nil
}

// Change is one difference between baseline and current state.
type Change struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // added, removed, modified, permissions
	Old  *Entry `json:"old,omitempty"`
	New  *Entry `json:"new,omitempty"`
}

// Report is the result of a comparison.
type Report struct {
	Root     string      `json:"root"`
	Checked  time.Time   `json:"checked"`
	Files    int         `json:"files"`
	Added    []Change    `json:"added"`
	Removed  []Change    `json:"removed"`
	Modified []Change    `json:"modified"`
	Perms    []Change    `json:"permissions"`
	Errors   []ScanError `json:"errors"`
}

// Drift reports whether anything changed.
func (r *Report) Drift() bool {
	return len(r.Added)+len(r.Removed)+len(r.Modified)+len(r.Perms) > 0
}

// Compare diffs the baseline against current files.
func Compare(b *Baseline, current map[string]Entry, errs []ScanError) *Report {
	r := &Report{Root: b.Root, Checked: time.Now().UTC().Truncate(time.Second),
		Files: len(current), Added: []Change{}, Removed: []Change{},
		Modified: []Change{}, Perms: []Change{}, Errors: errs}
	if r.Errors == nil {
		r.Errors = []ScanError{}
	}
	unreadable := map[string]bool{}
	for _, e := range errs {
		unreadable[e.Path] = true
	}
	for p, old := range b.Files {
		cur, ok := current[p]
		if !ok {
			if !unreadable[p] {
				r.Removed = append(r.Removed, Change{Path: p, Kind: "removed", Old: &old})
			}
			continue
		}
		if cur.SHA256 != old.SHA256 || cur.Link != old.Link {
			r.Modified = append(r.Modified, Change{Path: p, Kind: "modified", Old: &old, New: &cur})
		}
		if cur.Mode != old.Mode {
			r.Perms = append(r.Perms, Change{Path: p, Kind: "permissions", Old: &old, New: &cur})
		}
	}
	for p, cur := range current {
		if _, ok := b.Files[p]; !ok {
			r.Added = append(r.Added, Change{Path: p, Kind: "added", New: &cur})
		}
	}
	for _, list := range [][]Change{r.Added, r.Removed, r.Modified, r.Perms} {
		sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	}
	return r
}

// Fingerprint summarises a report so watch mode can tell whether the drift
// changed between two checks.
func (r *Report) Fingerprint() string {
	h := sha256.New()
	for _, list := range [][]Change{r.Added, r.Removed, r.Modified, r.Perms} {
		for _, c := range list {
			fmt.Fprintf(h, "%s|%s|", c.Kind, c.Path)
			if c.New != nil {
				fmt.Fprintf(h, "%s|%s|", c.New.SHA256, c.New.Mode)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
