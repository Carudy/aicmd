package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/session"
	"github.com/Carudy/pai/internal/tui"
)

// A session that has never run can be given a schedule: the store already flips
// mode in the same UPDATE that writes the spec, so the only thing that refused it
// was a mode comparison. Promotion is how a chat session gains a watcher and
// becomes eligible for a group, instead of the two being decided at creation.
func TestPromoteAYoungSessionToResident(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	workspace := t.TempDir()

	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(session.Meta{Name: "notes", Role: "devops", Cwd: workspace}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	path := writeManifest(t, t.TempDir(), `
[service]
goal = "watch the inbox"
role = "devops"
workspace = "`+workspace+`"

[[watcher]]
name = "tick"
interval = "30s"
`)
	var out bytes.Buffer
	log := tui.NewLogger(&out, false)
	if code := runServiceCmd(context.Background(), []string{"edit", "notes", "--file", path}, &out, log); code != 0 {
		t.Fatalf("promoting a young session failed: %s", out.String())
	}

	check, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	ss := check.(session.ServiceStore)
	info, err := ss.ServiceInfo("notes")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode != session.ModeService {
		t.Fatalf("mode = %q, want service: promotion did not persist", info.Mode)
	}
	if info.Spec == "" {
		t.Fatal("promotion wrote no manifest")
	}
	watchers, err := ss.Watchers(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(watchers) != 1 {
		t.Fatalf("watchers = %d, want the manifest's one", len(watchers))
	}
}

// A session with a transcript was produced by one role in one directory. A
// schedule must not silently swap either: every earlier reply was written under
// the old pair, and changing it would leave a transcript that never happened.
func TestPromotionRefusesToRewriteHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	workspace := t.TempDir()

	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(session.Meta{Name: "talked", Role: "devops", Cwd: workspace}); err != nil {
		t.Fatal(err)
	}
	rec := session.NewRecorder(store, "talked")
	if err := rec.AppendTurn(core.Turn{Role: "user", Kind: core.KindInput, Content: "do something"}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	other := t.TempDir()
	path := writeManifest(t, t.TempDir(), `
[service]
goal = "move it"
role = "coder"
workspace = "`+other+`"
`)
	var out bytes.Buffer
	log := tui.NewLogger(&out, false)
	code := runServiceCmd(context.Background(), []string{"edit", "talked", "--file", path}, &out, log)
	if code == 0 {
		t.Fatalf("a promotion rewrote history's role and workspace: %s", out.String())
	}
	if got := out.String(); !strings.Contains(got, "history") {
		t.Fatalf("the refusal does not explain itself: %s", got)
	}
}
