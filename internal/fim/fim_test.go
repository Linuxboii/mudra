package fim

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustMatcher(t *testing.T, pats ...string) *Matcher {
	t.Helper()
	m, err := NewMatcher(pats)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestScanHashes(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "hello\n")
	write(t, dir, "sub/b.txt", "")
	files, errs, err := Scan(dir, Options{})
	if err != nil || len(errs) != 0 {
		t.Fatalf("scan: %v %v", err, errs)
	}
	if got := files["a.txt"].SHA256; got != "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03" {
		t.Errorf("sha256(hello\\n) = %s", got)
	}
	if got := files["sub/b.txt"].SHA256; got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Errorf("sha256('') = %s", got)
	}
	if files["a.txt"].Size != 6 {
		t.Errorf("size = %d", files["a.txt"].Size)
	}
}

func TestCompareDetectsAllKinds(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "keep.txt", "same")
	write(t, dir, "edit.txt", "v1")
	write(t, dir, "gone.txt", "bye")
	write(t, dir, "mode.sh", "#!/bin/sh\n")
	b, _, err := Build(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}

	write(t, dir, "edit.txt", "v2")
	write(t, dir, "new/file.txt", "hi")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	// On Windows only the read-only bit is meaningful.
	newMode := os.FileMode(0o755)
	if runtime.GOOS == "windows" {
		newMode = 0o444
	}
	if err := os.Chmod(filepath.Join(dir, "mode.sh"), newMode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "mode.sh"), 0o644) })

	cur, errs, _ := Scan(dir, Options{})
	r := Compare(b, cur, errs)
	if !r.Drift() {
		t.Fatal("expected drift")
	}
	check := func(name string, list []Change, want string) {
		if len(list) != 1 || list[0].Path != want {
			t.Errorf("%s = %+v, want [%s]", name, list, want)
		}
	}
	check("added", r.Added, "new/file.txt")
	check("removed", r.Removed, "gone.txt")
	check("modified", r.Modified, "edit.txt")
	check("permissions", r.Perms, "mode.sh")
}

func TestNoDrift(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "x", "1")
	b, _, _ := Build(dir, Options{})
	cur, errs, _ := Scan(dir, Options{})
	if r := Compare(b, cur, errs); r.Drift() {
		t.Fatalf("unexpected drift: %+v", r)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "x", "1")
	b, _, _ := Build(dir, Options{Ignore: mustMatcher(t, "*.log")})
	p := filepath.Join(t.TempDir(), "base.json")
	if err := b.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Files["x"] != b.Files["x"] || len(got.Ignore) != 1 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if err := os.WriteFile(p, []byte(`{"version":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("expected version error")
	}
}

func TestIgnoreDuringScan(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "app.log", "x")
	write(t, dir, "src/main.go", "x")
	write(t, dir, "src/cache/blob", "x")
	write(t, dir, "node_modules/pkg/index.js", "x")
	write(t, dir, "keep.log", "x")
	m := mustMatcher(t, "*.log", "!keep.log", "node_modules/", "src/**/cache/**")
	files, _, _ := Scan(dir, Options{Ignore: m})
	want := map[string]bool{"src/main.go": true, "keep.log": true}
	if len(files) != len(want) {
		t.Fatalf("files = %v", files)
	}
	for k := range want {
		if _, ok := files[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
}

func TestExclude(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a", "1")
	write(t, dir, ".mudra.json", "{}")
	files, _, _ := Scan(dir, Options{Exclude: []string{filepath.Join(dir, ".mudra.json")}})
	if _, ok := files[".mudra.json"]; ok || len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
}

func TestMatcher(t *testing.T) {
	cases := []struct {
		pats  []string
		path  string
		isDir bool
		want  bool
	}{
		{[]string{"*.tmp"}, "a/b/c.tmp", false, true},
		{[]string{"*.tmp"}, "a/b/c.txt", false, false},
		{[]string{"build/out"}, "build/out", true, true},
		{[]string{"build/out"}, "x/build/out", true, false},
		{[]string{"/root.txt"}, "root.txt", false, true},
		{[]string{"logs/"}, "logs", true, true},
		{[]string{"logs/"}, "logs", false, false},
		{[]string{"**/secret?.txt"}, "a/b/secret1.txt", false, true},
		{[]string{"**/secret?.txt"}, "secret1.txt", false, true},
		{[]string{"data/**"}, "data/x/y", false, true},
		{[]string{"[ab].txt"}, "b.txt", false, true},
		{[]string{"[!ab].txt"}, "b.txt", false, false},
		{[]string{"*.txt", "!keep.txt"}, "keep.txt", false, false},
		{[]string{"# comment", ""}, "x", false, false},
	}
	for _, c := range cases {
		m := mustMatcher(t, c.pats...)
		if got := m.Ignored(c.path, c.isDir); got != c.want {
			t.Errorf("%v on %q (dir=%v) = %v, want %v", c.pats, c.path, c.isDir, got, c.want)
		}
	}
	if _, err := NewMatcher([]string{"[abc"}); err == nil {
		t.Error("expected error for unclosed class")
	}
}

func TestFingerprintChanges(t *testing.T) {
	a := &Report{Added: []Change{{Path: "x", Kind: "added", New: &Entry{SHA256: "1"}}}}
	b := &Report{Added: []Change{{Path: "x", Kind: "added", New: &Entry{SHA256: "2"}}}}
	if a.Fingerprint() == b.Fingerprint() {
		t.Fatal("fingerprints should differ")
	}
}
