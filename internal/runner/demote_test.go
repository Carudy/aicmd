package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func stoppedServiceManager(t *testing.T) (*Manager, *serviceTestBackend) {
	t.Helper()
	backend := &serviceTestBackend{
		meta: Meta{Name: "svc", ID: "s1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()},
	}
	m := New(context.Background(), backend, 4)
	t.Cleanup(m.Close)
	m.mu.Lock()
	m.setResidentLocked(resident{name: "svc", id: "s1", spec: `{"goal":"g"}`, res: residencyStopped})
	m.mu.Unlock()
	return m, backend
}

// Removing a schedule is the inverse of promotion: the resident record goes and
// the backend is asked to drop the manifest. The transcript, role, and directory
// are not this call's business.
func TestDemoteStoppedResident(t *testing.T) {
	m, backend := stoppedServiceManager(t)
	if err := m.DemoteService("svc"); err != nil {
		t.Fatalf("DemoteService: %v", err)
	}
	if len(backend.demoted) != 1 || backend.demoted[0] != "svc" {
		t.Fatalf("backend demoted %v, want [svc]", backend.demoted)
	}
	if _, ok := m.residentState("svc"); ok {
		t.Fatal("the resident record survived the demotion")
	}
	if m.isService("svc") {
		t.Fatal("a demoted session is still schedulable")
	}
}

// A scheduled session must be stopped first: its timer would otherwise wake a
// session that no longer has a schedule.
func TestDemoteRefusesAScheduledSession(t *testing.T) {
	m, backend := stoppedServiceManager(t)
	m.mu.Lock()
	r, _ := m.residentLocked("svc")
	r.res = residencyScheduled
	m.setResidentLocked(r)
	m.mu.Unlock()

	err := m.DemoteService("svc")
	if err == nil || !strings.Contains(err.Error(), "stop the session") {
		t.Fatalf("err = %v, want a refusal that says to stop it first", err)
	}
	if len(backend.demoted) != 0 {
		t.Fatalf("the backend was demoted anyway: %v", backend.demoted)
	}
	if _, ok := m.residentState("svc"); !ok {
		t.Fatal("a refused demotion dropped the resident record")
	}
}

// A non-lead group member leaves its group on demotion: membership is defined as
// residency, and a member with no schedule would still be mailed and still get a
// roster it has no watcher tools to answer with. The remaining members are
// flagged so their next activation rebuilds the smaller roster.
func TestDemoteRemovesANonLeadMemberFromItsGroup(t *testing.T) {
	m, backend := groupManager(t)
	backend.seed("hydro", "c1", [][2]string{{"c1", "coord"}, {"h1", "hydro"}, {"m1", "met"}})
	// A live worker for another member, to see the roster flag travel.
	ctx, cancel := context.WithCancel(m.ctx)
	m.mu.Lock()
	m.entries["coord"] = &worker{m: m, name: "coord", ctx: ctx, cancel: cancel, mode: ModeService, state: StateSuspended}
	m.mu.Unlock()

	if err := m.StopService("met"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := m.DemoteService("met"); err != nil {
		t.Fatalf("DemoteService: %v", err)
	}
	if _, in, err := backend.GroupBySession("m1"); err != nil || in {
		t.Fatalf("met is still in a group: in=%v err=%v", in, err)
	}
	g, found, _ := backend.GroupByName("hydro")
	if !found {
		t.Fatal("the group itself was deleted")
	}
	if g.Members != 2 {
		t.Fatalf("members = %d, want 2 (coord and hydro)", g.Members)
	}
	m.mu.Lock()
	flagged := m.entries["coord"] != nil && m.entries["coord"].groupDirty
	m.mu.Unlock()
	if !flagged {
		t.Fatal("a remaining member was not flagged to rebuild its roster")
	}
}

// The lead is refused, not reassigned: a group without a lead cannot be
// addressed, and that is the operator's decision to make.
func TestDemoteRefusesAGroupLead(t *testing.T) {
	m, backend := groupManager(t)
	backend.seed("hydro", "c1", [][2]string{{"c1", "coord"}, {"h1", "hydro"}, {"m1", "met"}})

	if err := m.StopService("coord"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	err := m.DemoteService("coord")
	if err == nil || !strings.Contains(err.Error(), "lead of group") {
		t.Fatalf("err = %v, want a lead refusal", err)
	}
	if len(backend.demoted) != 0 {
		t.Fatalf("a lead was demoted anyway: %v", backend.demoted)
	}
	if _, ok := m.residentState("coord"); !ok {
		t.Fatal("a refused demotion dropped the resident record")
	}
	if _, in, _ := backend.GroupBySession("c1"); !in {
		t.Fatal("the lead left its group despite the refusal")
	}
}

// A chat session has no schedule to remove. The backend can demote, so the
// refusal comes from the missing record rather than from a capability check.
func TestDemoteRefusesANonResident(t *testing.T) {
	m := New(context.Background(), &serviceTestBackend{
		meta: Meta{Name: "chatty", Mode: ModeChat, Cwd: t.TempDir(), CreatedAt: time.Now()},
	}, 2)
	defer m.Close()
	if err := m.DemoteService("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}
