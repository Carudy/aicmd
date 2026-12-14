package runner

import (
	"context"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

// idBackend returns a session id from PrepareWorkspace, the way the real store
// does. The shared fake returns none, which is why the nested-lock bug in the
// chat worker's id write shipped undetected: the block that deadlocked ran only
// when meta.ID was non-empty.
type idBackend struct {
	workspaceBackend
}

func (b *idBackend) PrepareWorkspace(name, cwd string) (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), Meta, error) {
	cfg, p, rec, history, cleanup, err := b.Prepare(name)
	return cfg, p, rec, history, cleanup, Meta{Name: name, ID: "sid-" + name, Cwd: b.dir, CreatedAt: bornAt}, err
}

// The first message of a chat session with an id must not deadlock the manager.
// The worker took m.mu, wrote the id, and took m.mu again to update the resident
// record; Go's mutex is not reentrant, so the worker froze holding the lock and
// every other call through the manager blocked behind it.
func TestChatWorkerWithSessionIDDoesNotDeadlock(t *testing.T) {
	b := &idBackend{workspaceBackend: workspaceBackend{dir: t.TempDir()}}
	m := New(context.Background(), b, 1)
	defer m.Close()

	if err := m.Send("one", "task"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := m.Snapshot("one"); err != nil {
			t.Fatalf("timestamp/snapshot: %v", err)
		}
		m.mu.Lock()
		r, ok := m.residentLocked("one")
		m.mu.Unlock()
		if ok && r.id == "sid-one" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("chat worker never recorded its id (resident=%+v ok=%v)", r, ok)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
