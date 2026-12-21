package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkedOpenCodePlan(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	dir := filepath.Join(tmp, "opencode")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.ToSlash(filepath.Join(dir, "plan-166.md"))
	if err := os.WriteFile(path, []byte("# Plan"), 0600); err != nil {
		t.Fatal(err)
	}
	e := Event{ID: "reply", Type: "assistant", Data: map[string]any{"harness": "opencode"}, Text: "[Plan](" + path + ")"}
	a := app{state: diskState{Sessions: []Session{{ID: "chat", Events: []Event{e}}}}}
	r := httptest.NewRequest("GET", "/file?eventId=reply", nil)
	r.SetPathValue("id", "chat")
	if !a.linkedOpenCodePlan(r, path) {
		t.Fatal("linked temporary plan was rejected")
	}
	r.SetPathValue("id", "other")
	if a.linkedOpenCodePlan(r, path) {
		t.Fatal("accepted link from another conversation")
	}
}

func TestReadViewerFile(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"plan.md":    "# Plano\n\nRegularização do deploy.\n",
		"empty.txt":  "",
		"binary.bin": "\x00\xff",
		"large.txt":  strings.Repeat("x", maxViewerFileBytes+1),
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"plan.md", "empty.txt"} {
		text, err := readViewerFile(root, name)
		want, _ := os.ReadFile(filepath.Join(root, name))
		if err != nil || text != string(want) {
			t.Fatalf("%s: text=%q error=%v", name, text, err)
		}
	}
	for _, name := range []string{"../outside.md", "C:/outside.md", "missing.md", "binary.bin", "large.txt", "."} {
		if _, err := readViewerFile(root, name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err == nil {
		if _, err := readViewerFile(root, "outside/secret.md"); err == nil {
			t.Error("accepted a file outside the root")
		}
	}
}
