package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeGH(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestParseRepositoryKeepsNamesInsideTheRoot(t *testing.T) {
	for value, want := range map[string]string{"loadsmart/api": "loadsmart/api", " a-b/c.d_e ": "a-b/c.d_e", "owner/repo.git": "owner/repo"} {
		owner, repo, err := parseRepository(value)
		if err != nil || owner+"/"+repo != want {
			t.Errorf("parseRepository(%q) = %q/%q, %v; want %q", value, owner, repo, err, want)
		}
	}
	for _, value := range []string{"", "api", "owner/", "/repo", "owner/..", "owner/.", "../repo", "owner/a/b", "-owner/repo", "https://github.com/a/b", "git@github.com:a/b", "owner/re po", "owner/x\x1b"} {
		if _, _, err := parseRepository(value); err == nil {
			t.Errorf("parseRepository(%q) accepted", value)
		}
	}
	if got := clonePath("/src", "loadsmart", "api"); got != "/src/github.com/loadsmart/api" {
		t.Fatalf("clonePath = %q", got)
	}
}

func TestCloneConfigIsValidated(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", "/home/tester")
	writeSessionsConfig(t, "[sessions]\nclone_owners = [\"loadsmart\", \"raphapr\"]\nclone_root = \"~/repos\"\n")
	config, err := loadSessionsConfig()
	if err != nil || config.cloneRoot != "/home/tester/repos" || strings.Join(config.cloneOwners, ",") != "loadsmart,raphapr" {
		t.Fatalf("clone config = %#v, %v", config, err)
	}
	for data, want := range map[string]string{
		"[sessions]\nclone_owners = [\"loadsmart\"]\n":                     "needs sessions.clone_root",
		"[sessions]\nclone_owners = [\"../etc\"]\nclone_root = \"/src\"\n": `invalid owner "../etc"`,
		"[sessions]\nclone_root = \"repos\"\n":                             "clone_root must be an absolute path",
	} {
		writeSessionsConfig(t, data)
		if _, err := loadSessionsConfig(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q error = %v, want %q", data, err, want)
		}
	}
}

func TestCloneRepositoryOnlyRemovesWhatItCreated(t *testing.T) {
	root := t.TempDir()
	log := filepath.Join(t.TempDir(), "gh.log")
	t.Setenv("GH_LOG", log)
	// $3 is the repository and $4 the target directory of `gh repo clone`.
	writeFakeGH(t, `echo "$*" >>"$GH_LOG"
case "$3" in
ok/*) git init -q "$4" ;;
fail/*) touch "$4/partial"; echo "fatal: repository not found" >&2; exit 1 ;;
slow/*) touch "$4/partial"; sleep 5 ;;
esac
`)

	path := clonePath(root, "ok", "api")
	if err := cloneRepository(context.Background(), "ok/api", path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatalf("clone missing: %v", err)
	}
	// An existing clone is reused without calling gh again.
	if err := cloneRepository(context.Background(), "ok/api", path); err != nil {
		t.Fatalf("existing clone = %v", err)
	}
	if data, _ := os.ReadFile(log); strings.Count(string(data), "repo clone") != 1 {
		t.Fatalf("gh calls = %q", data)
	}

	// A failed clone removes the directory it created, and names gh's error.
	failed := clonePath(root, "fail", "api")
	if err := cloneRepository(context.Background(), "fail/api", failed); err == nil || !strings.Contains(err.Error(), "clone fail/api: fatal: repository not found") {
		t.Fatalf("failed clone = %v", err)
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Fatalf("failed clone left %s: %v", failed, err)
	}

	// A directory that is not the clone is refused and left untouched.
	mine := clonePath(root, "ok", "mine")
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mine, "notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cloneRepository(context.Background(), "ok/mine", mine); err == nil || !strings.Contains(err.Error(), "exists and is not a clone") {
		t.Fatalf("existing directory = %v", err)
	}
	if _, err := os.Stat(filepath.Join(mine, "notes.txt")); err != nil {
		t.Fatalf("user file removed: %v", err)
	}

	// Cancelling stops gh and removes the partial clone.
	slow := clonePath(root, "slow", "api")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := cloneRepository(ctx, "slow/api", slow); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("cancelled clone = %v", err)
	}
	if _, err := os.Stat(slow); !os.IsNotExist(err) {
		t.Fatalf("cancelled clone left %s: %v", slow, err)
	}
}

func TestClonedSessionReusesDiscoveryNames(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeFakeTmux(t, "exit 0\n")
	root := t.TempDir()
	other, clone := filepath.Join(root, "other", "api"), filepath.Join(root, "loadsmart", "api")
	for _, dir := range []string{other, clone} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A configured session already uses the name api for another path.
	writeSessionsConfig(t, "[[sessions.entries]]\nname = \"api\"\npath = \""+other+"\"\n")
	session, err := clonedSession(clone)
	if err != nil || session.target != "loadsmart-api" || session.cwd != clone || session.sessionSource == "" {
		t.Fatalf("cloned session = %#v, %v", session, err)
	}
	// A clone that is already a configured session opens that session.
	if session, err = clonedSession(other); err != nil || session.target != "api" || session.sessionSource != "config" {
		t.Fatalf("configured clone session = %#v, %v", session, err)
	}
}
