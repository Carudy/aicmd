package runner

import (
	"context"
	"testing"
	"time"
)

// renamingBackend is the service double plus the rename a real backend has.
type renamingBackend struct {
	*serviceTestBackend
	renamedTo string
}

func (b *renamingBackend) Rename(_, newName string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.renamedTo = newName
	b.meta.Name = newName
	return nil
}

// A rename moves one value. Identity, cached spec, and stopped state travel with
// the name because they are one record; three parallel maps used to be migrated by
// hand, and the round that forgot one left start/stop answering ErrNotFound for
// both the old and the new name.
func TestRenameMovesTheWholeRecord(t *testing.T) {
	backend := &renamingBackend{serviceTestBackend: &serviceTestBackend{
		meta: Meta{Name: "old", ID: "id-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
	}}
	m := New(context.Background(), backend, 4)
	defer m.Close()
	m.mu.Lock()
	m.setResidentLocked(resident{name: "old", id: "id-1", spec: `{"goal":"watch"}`, res: residencyStopped})
	m.mu.Unlock()

	if err := m.Rename("old", "new"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, stale := m.residentState("old"); stale {
		t.Fatal("the old name still resolves")
	}
	r, ok := m.residentState("new")
	if !ok {
		t.Fatal("the new name does not resolve")
	}
	if r.id != "id-1" || r.spec != `{"goal":"watch"}` || r.res != residencyStopped {
		t.Fatalf("the record lost a field in the move: %+v", r)
	}
	if r.name != "new" {
		t.Fatalf("the record kept its old name inside: %q", r.name)
	}
}

// A rename must leave a running activation alone: the scheduler routes an
// activation's end back by name, so moving the timer out from under it would lose
// the next wake. Refusing leaves both the scheduler and the store untouched.
func TestRenameRefusesWhileAnActivationRuns(t *testing.T) {
	backend := &renamingBackend{serviceTestBackend: &serviceTestBackend{
		meta: Meta{Name: "old", ID: "id-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
	}}
	m := New(context.Background(), backend, 4)
	defer m.Close()
	m.mu.Lock()
	m.setResidentLocked(resident{name: "old", id: "id-1", res: residencyScheduled})
	m.mu.Unlock()
	m.scheduler.Register("old", nil)
	m.scheduler.mu.Lock()
	m.scheduler.sessions["old"].running = true
	m.scheduler.mu.Unlock()

	if err := m.Rename("old", "new"); err == nil {
		t.Fatal("renaming a service mid-activation succeeded")
	}
	if backend.renamedTo != "" {
		t.Fatalf("the store was renamed anyway: %q", backend.renamedTo)
	}
	if !m.isService("old") {
		t.Fatal("a refused rename moved the cached name")
	}
}

// A chat-only session can carry an id for the board and still not be woken, which
// is the point of separating the two in one record: the id answers where a
// message goes, the residency answers whether anything can reach it.
func TestChatOnlySessionIsNotResident(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 2)
	defer m.Close()
	m.mu.Lock()
	m.setResidentLocked(resident{name: "chatty", id: "id-chat"})
	m.mu.Unlock()

	if m.isService("chatty") {
		t.Fatal("a session with no residency was reported as schedulable")
	}
	if r, _ := m.residentState("chatty"); r.id != "id-chat" {
		t.Fatalf("the board cannot address it: %+v", r)
	}
	if r, ok := m.residentState("unknown"); ok || r.id != "" {
		t.Fatalf("an unknown session resolved: %+v", r)
	}
}
