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

// A stopped service can lose its schedule through the CLI: the session keeps its
// transcript, role, and directory, and only residency goes. This is the inverse
// of promotion, and the two together are the whole "kind is a setting" story.
func TestDemoteAServiceKeepsTheSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	workspace := t.TempDir()
	// The manifest resolves symlinks (macOS /var → /private/var), so the session
	// is created in the resolved path the promotion guard will compare against.
	if resolved, err := filepath.EvalSymlinks(workspace); err == nil {
		workspace = resolved
	}

	store, err := session.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(session.Meta{Name: "notes", Role: "devops", Cwd: workspace}); err != nil {
		t.Fatal(err)
	}
	rec := session.NewRecorder(store, "notes")
	if err := rec.AppendTurn(core.Turn{Role: "user", Kind: core.KindInput, Content: "do something"}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	manifest := writeManifest(t, t.TempDir(), `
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
	if code := runServiceCmd(context.Background(), []string{"edit", "notes", "--file", manifest}, &out, log); code != 0 {
		t.Fatalf("promote: %s", out.String())
	}
	if code := runServiceCmd(context.Background(), []string{"stop", "notes"}, &out, log); code != 0 {
		t.Fatalf("stop: %s", out.String())
	}
	out.Reset()
	if code := runServiceCmd(context.Background(), []string{"demote", "notes"}, &out, log); code != 0 {
		t.Fatalf("demote: %s", out.String())
	}
	if !strings.Contains(out.String(), "ordinary session") {
		t.Fatalf("demote said %q", out.String())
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
	if info.Mode != session.ModeChat {
		t.Fatalf("mode = %q, want chat", info.Mode)
	}
	if info.Spec != "" || info.State != "" {
		t.Fatalf("the schedule survived: spec=%q state=%q", info.Spec, info.State)
	}
	watchers, err := ss.Watchers(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(watchers) != 0 {
		t.Fatalf("watchers = %d, want none", len(watchers))
	}
	if info.Turns == 0 {
		t.Fatal("the transcript was dropped with the schedule")
	}
}

// A scheduled session must be stopped before its schedule goes: its timer would
// otherwise wake a session that no longer has a schedule.
func TestDemoteRefusesARunningService(t *testing.T) {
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
	manifest := writeManifest(t, t.TempDir(), `
[service]
goal = "watch"
role = "devops"
workspace = "`+workspace+`"
`)
	var out bytes.Buffer
	log := tui.NewLogger(&out, false)
	if code := runServiceCmd(context.Background(), []string{"edit", "notes", "--file", manifest}, &out, log); code != 0 {
		t.Fatalf("promote: %s", out.String())
	}
	// Newly promoted sessions are stopped, so start it first to reach the refusal.
	if code := runServiceCmd(context.Background(), []string{"start", "notes"}, &out, log); code != 0 {
		t.Fatalf("start: %s", out.String())
	}
	out.Reset()
	if code := runServiceCmd(context.Background(), []string{"demote", "notes"}, &out, log); code == 0 {
		t.Fatalf("demoting a running service succeeded: %s", out.String())
	}
	if !strings.Contains(out.String(), "stop it") {
		t.Fatalf("the refusal does not say how: %s", out.String())
	}
}
