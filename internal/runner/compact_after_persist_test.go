package runner

import (
	"context"
	"errors"
	"testing"
)

// persistLimitBackend records the persisted threshold through the optional
// CompactAfterBackend capability so the manager's persistence path is observable.
type persistLimitBackend struct {
	limitBackend
	stored  map[string]int
	cleared []string
	err     error
	target  Meta
}

func (b *persistLimitBackend) List() ([]Meta, error) { return []Meta{b.target}, nil }
func (b *persistLimitBackend) Rename(oldName, newName string) error {
	b.target.Name = newName
	return nil
}
func (b *persistLimitBackend) SetCompactAfter(name string, tokens int) error {
	if b.err != nil {
		return b.err
	}
	if b.stored == nil {
		b.stored = make(map[string]int)
	}
	if tokens < 0 {
		delete(b.stored, name)
		b.cleared = append(b.cleared, name)
		return nil
	}
	b.stored[name] = tokens
	return nil
}

// A per-session compaction threshold is persisted so a serve restart keeps it:
// StartServices reloads the stored value instead of reverting to the default.
func TestStartServicesReloadsPersistedCompactAfter(t *testing.T) {
	stored := 45000
	b := &persistLimitBackend{
		limitBackend: limitBackend{def: 200000},
		target:       Meta{Name: "chat", ID: "sid-1", Mode: ModeChat, CompactAfter: &stored},
	}
	m := New(context.Background(), b, 2)
	defer m.Close()
	if err := m.StartServices(); err != nil {
		t.Fatal(err)
	}
	got, err := m.CompactAfter("chat")
	if err != nil || got != 45000 {
		t.Fatalf("CompactAfter = (%d, %v), want the persisted 45000", got, err)
	}
	if !m.HasCompactAfter("chat") {
		t.Fatal("reloaded value should count as the session's own override")
	}
}

// Setting a threshold persists through the optional backend, and clearing it
// persists the clear. A failed write must not leave the new value in memory.
func TestCompactAfterPersistsAndRollsBackOnFailure(t *testing.T) {
	b := &persistLimitBackend{
		limitBackend: limitBackend{def: 200000},
		target:       Meta{Name: "one", ID: "sid-1", Mode: ModeChat},
	}
	m := New(context.Background(), b, 2)
	defer m.Close()
	// Set through the manager on a known session.
	if err := m.SetCompactAfter("one", 32000); err != nil {
		t.Fatal(err)
	}
	if b.stored["one"] != 32000 {
		t.Fatalf("persisted = %d, want 32000", b.stored["one"])
	}
	// A failed persist must revert the in-memory value to what it was before.
	b.err = errors.New("disk full")
	if err := m.SetCompactAfter("one", 9000); !errors.Is(err, b.err) {
		t.Fatalf("set error = %v", err)
	}
	if got, _ := m.CompactAfter("one"); got != 32000 {
		t.Fatalf("memory after failed persist = %d, want 32000", got)
	}
	// Clearing persists a negative (clear) and is observable through the backend.
	b.err = nil
	if err := m.SetCompactAfter("one", -1); err != nil {
		t.Fatal(err)
	}
	if len(b.cleared) != 1 || b.cleared[0] != "one" {
		t.Fatalf("cleared = %v", b.cleared)
	}
	if m.HasCompactAfter("one") {
		t.Fatal("cleared override still reported")
	}
}

// compactAfterOverride on a worker uses the manager map; a rename moves the
// cached threshold to the new name so the row's companion cache follows it.
func TestRenameCarriesCompactAfter(t *testing.T) {
	b := &persistLimitBackend{
		limitBackend: limitBackend{def: 200000},
		target:       Meta{Name: "old", ID: "sid-1", Mode: ModeChat},
	}
	m := New(context.Background(), b, 2)
	defer m.Close()
	m.mu.Lock()
	m.compactAfter["old"] = 42000
	m.mu.Unlock()
	if err := m.Rename("old", "new"); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.CompactAfter("new"); got != 42000 {
		t.Fatalf("new name lost the threshold: %d", got)
	}
	if m.HasCompactAfter("old") {
		t.Fatal("old name kept the threshold after rename")
	}
}
