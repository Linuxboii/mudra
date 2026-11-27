package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIEndToEnd(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "conf.ini"), []byte("a=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "debug.log"), []byte("noise"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := run([]string{"init", dir, "-ignore", "*.log"}, &out, &errb); rc != 0 {
		t.Fatalf("init rc=%d stderr=%s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "1 files") {
		t.Fatalf("init output: %s", out.String())
	}
	// Re-init without -force must refuse.
	if rc := run([]string{"init", dir}, &out, &errb); rc != 2 {
		t.Fatalf("expected refusal, rc=%d", rc)
	}

	out.Reset()
	if rc := run([]string{"check", "-no-color", dir}, &out, &errb); rc != 0 {
		t.Fatalf("clean check rc=%d out=%s", rc, out.String())
	}
	// Changing an ignored file is not drift.
	_ = os.WriteFile(filepath.Join(dir, "debug.log"), []byte("more noise"), 0o644)
	if rc := run([]string{"check", dir}, &out, &errb); rc != 0 {
		t.Fatalf("ignored change caused drift")
	}

	_ = os.WriteFile(filepath.Join(dir, "conf.ini"), []byte("a=2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "dropper.sh"), []byte("x"), 0o644)
	out.Reset()
	if rc := run([]string{"check", dir, "-json"}, &out, &errb); rc != 1 {
		t.Fatalf("drift check rc=%d", rc)
	}
	var rep struct {
		Added    []struct{ Path string } `json:"added"`
		Modified []struct{ Path string } `json:"modified"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if len(rep.Added) != 1 || rep.Added[0].Path != "dropper.sh" ||
		len(rep.Modified) != 1 || rep.Modified[0].Path != "conf.ini" {
		t.Fatalf("report: %+v", rep)
	}

	out.Reset()
	if rc := run([]string{"watch", dir, "-interval", "10ms", "-count", "3", "-no-color"}, &out, &errb); rc != 1 {
		t.Fatalf("watch rc=%d", rc)
	}
	// State does not change between checks, so only the first is printed.
	if n := strings.Count(out.String(), "check #"); n != 1 {
		t.Fatalf("watch printed %d reports:\n%s", n, out.String())
	}
}

func TestCLIErrors(t *testing.T) {
	var out, errb bytes.Buffer
	if rc := run(nil, &out, &errb); rc != 2 {
		t.Fatal("no args should be usage error")
	}
	if rc := run([]string{"bogus"}, &out, &errb); rc != 2 {
		t.Fatal("unknown command should fail")
	}
	if rc := run([]string{"check", t.TempDir()}, &out, &errb); rc != 2 {
		t.Fatal("missing baseline should fail with 2")
	}
	if rc := run([]string{"version"}, &out, &errb); rc != 0 {
		t.Fatal("version failed")
	}
}
