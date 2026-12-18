package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProjectDoesNotAdoptExistingDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "projects")
	t.Setenv("PARROT_PROJECT_HOME", root)
	dir := filepath.Join(root, "case1")
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := projectDir("../case1"); err == nil {
		t.Fatal("accepted path traversal")
	}
	if _, err := lockProject(dir, true); err == nil {
		t.Fatal("adopted existing directory")
	}
	if err := stopNamedProject(context.Background(), "case1"); err == nil {
		t.Fatal("stopped unmanaged project")
	}
	if _, err := os.Stat(filepath.Join(dir, "run")); err != nil {
		t.Fatal(err)
	}
}

func TestProjectLifecycle(t *testing.T) {
	image := os.Getenv("PARROT_TEST_IMAGE")
	if image == "" {
		t.Skip("requires local image")
	}
	root := filepath.Join(t.TempDir(), "projects")
	t.Setenv("PARROT_PROJECT_HOME", root)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	evidence := t.TempDir()
	type attachment struct {
		cid, work string
		release   func()
		err       error
	}
	open := func(name string) attachment {
		cid, work, release, err := openProject(ctx, name, image, "scope", evidence)
		return attachment{cid, work, release, err}
	}
	// This test runs openProject in the test binary; hold the reaper lock via
	// its normal child entry point (see TestMain below).
	results := make(chan attachment, 2)
	for range 2 {
		go func() { results <- open("alpha") }()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil {
		t.Fatalf("concurrent open: %v / %v", a.err, b.err)
	}
	t.Cleanup(func() { stopNamedProject(context.Background(), "alpha") })
	if a.cid != b.cid {
		t.Fatal("concurrent opens created different containers")
	}
	a.release()
	dir := filepath.Dir(b.work)
	if done, err := reapIfIdle(ctx, dir, b.cid); err != nil || done {
		t.Fatalf("reaped attached project: %v", err)
	}
	if _, _, _, err := openProject(ctx, "alpha", image, "other scope", evidence); err == nil {
		t.Fatal("attached incompatible scope")
	}
	changed := t.TempDir()
	if err := os.WriteFile(filepath.Join(changed, "new.log"), []byte("new input"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := openProject(ctx, "alpha", image, "scope", changed); err == nil {
		t.Fatal("attached incompatible evidence")
	}
	if _, err := dockerText(ctx, "exec", b.cid, "sh", "-ec", "echo shared > /work/report"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(b.work, "report")); err != nil || string(data) != "shared\n" {
		t.Fatalf("host report %q: %v", data, err)
	}
	c := open("beta")
	if c.err != nil {
		t.Fatal(c.err)
	}
	defer c.release()
	t.Cleanup(func() { stopNamedProject(context.Background(), "beta") })
	if _, err := dockerText(ctx, "exec", c.cid, "test", "!", "-e", "/work/report"); err != nil {
		t.Fatal("cross-project visibility:", err)
	}
	b.release()
	past := time.Now().Add(-2 * idleGrace)
	if err := os.Chtimes(filepath.Join(dir, "run", "users"), past, past); err != nil {
		t.Fatal(err)
	}
	if done, err := reapIfIdle(ctx, dir, b.cid); err != nil || !done {
		t.Fatalf("idle reap failed: %v", err)
	}
	next := open("alpha")
	if next.err != nil {
		t.Fatal(next.err)
	}
	defer next.release()
	if next.cid == b.cid {
		t.Fatal("replacement reused container ID")
	}
	if _, err := dockerText(ctx, "exec", b.cid, "true"); err == nil {
		t.Fatal("old binding still live")
	}
	if _, err := reapIfIdle(ctx, dir, b.cid); err != nil {
		t.Fatal(err)
	}
	if _, err := dockerText(ctx, "exec", next.cid, "test", "-s", "/work/report"); err != nil {
		t.Fatal("lost replacement or report:", err)
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "project-reap" {
		main()
		return
	}
	os.Exit(m.Run())
}
