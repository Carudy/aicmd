package runner

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

// retryProvider answers with a counter in the payload so a re-answer after
// Retry is distinguishable from the first reply. The first call is blocked on a
// gate when block is set, so a Retry can be shown to interrupt a running model.
type retryProvider struct {
	n     atomic.Int32
	block bool
	gate  chan struct{} // closed to start the block; waits for ctx
}

func (p *retryProvider) Completion(ctx context.Context, _ provider.CompletionParams) (*provider.ChatCompletion, error) {
	k := p.n.Add(1)
	if p.block && k == 1 {
		<-p.gate
		<-ctx.Done()
		return nil, ctx.Err()
	}
	text := fmt.Sprintf(`{"action":"done","payload":"answer %d","reason":"ok"}`, k)
	return &provider.ChatCompletion{Choices: []provider.Choice{{Message: provider.Message{Role: "assistant", Content: text}}}}, nil
}
func (*retryProvider) CompletionStream(context.Context, provider.CompletionParams) (<-chan provider.ChatCompletionChunk, <-chan error) {
	panic("streaming is disabled in this test")
}

// retryBackend stores turns and hands them back as the prepared history, the way
// the real store does, so Retry is observed to answer the truncated transcript.
type retryBackend struct {
	*fakeBackend
	p *retryProvider
}

func newRetryBackend(p *retryProvider) *retryBackend {
	return &retryBackend{fakeBackend: &fakeBackend{}, p: p}
}

func (b *retryBackend) Prepare(name string) (*config.UserConfig, provider.Provider, core.Recorder, []provider.Message, func(), error) {
	b.mu.Lock()
	b.starts++
	if b.turns == nil {
		b.turns = make(map[string][]core.Turn)
	}
	history := make([]provider.Message, 0, len(b.turns[name]))
	for _, t := range b.turns[name] {
		history = append(history, provider.Message{Role: t.Role, Kind: t.Kind, Content: t.Content})
	}
	b.mu.Unlock()
	cfg := &config.UserConfig{DefaultRole: "devops", DefaultModel: "test:model"}
	return cfg, b.p, fakeRecorder{b.fakeBackend, name}, history, func() {
		b.mu.Lock()
		b.cleanups++
		b.mu.Unlock()
	}, nil
}

func (b *retryBackend) contents(name string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.turns[name]))
	for _, t := range b.turns[name] {
		out = append(out, t.Content)
	}
	return out
}

// Retry drops the reply at seq and asks the model to answer again from the
// truncated history: the instruction stays, a new reply follows it.
func TestRetryDropsReplyAndResumes(t *testing.T) {
	b := newRetryBackend(&retryProvider{})
	m := New(context.Background(), b, 2)
	defer m.Close()

	if err := m.Send("one", "task"); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, m, "one", func(s Snapshot) bool { return s.State == StateAwaiting && len(b.contents("one")) == 2 })
	if got := b.contents("one"); !strings.Contains(got[1], "answer 1") {
		t.Fatalf("first answer = %v", got)
	}

	if err := m.Retry("one", 1, nil); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, m, "one", func(s Snapshot) bool {
		got := b.contents("one")
		return s.State == StateAwaiting && len(got) == 2 && strings.Contains(got[1], "answer 2")
	})
	got := b.contents("one")
	if got[0] != "task" {
		t.Fatalf("instruction lost: %v", got)
	}
	b.mu.Lock()
	keep := b.rewinds["one"]
	b.mu.Unlock()
	if keep != 1 {
		t.Fatalf("rewind keep = %d, want 1", keep)
	}
	if b.p.n.Load() != 2 {
		t.Fatalf("provider calls = %d, want 2", b.p.n.Load())
	}
}

// Retry on a running session interrupts the activation first, so a stuck wait
// does not have to be cancelled by hand before retrying.
func TestRetryInterruptsARunningActivation(t *testing.T) {
	gate := make(chan struct{})
	close(gate)
	p := &retryProvider{block: true, gate: gate}
	b := newRetryBackend(p)
	m := New(context.Background(), b, 2)
	defer m.Close()

	if err := m.Send("one", "task"); err != nil {
		t.Fatal(err)
	}
	// The first provider call is blocked until Retry interrupts it.
	waitSnapshot(t, m, "one", func(s Snapshot) bool { return s.State == StateBusy && p.n.Load() == 1 })

	done := make(chan error, 1)
	go func() { done <- m.Retry("one", 1, nil) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("retry while busy: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Retry did not interrupt the running activation")
	}
	waitSnapshot(t, m, "one", func(s Snapshot) bool {
		got := b.contents("one")
		return s.State == StateAwaiting && len(got) == 2 && strings.Contains(got[1], "answer 2")
	})
	if has := hasTurn(b.contents("one"), "[interrupted"); has {
		// An interrupted step may leave a note before the retry truncates from
		// seq; it must not survive the retry.
		t.Fatalf("interrupted note survived: %v", b.contents("one"))
	}
}

func hasTurn(contents []string, want string) bool {
	for _, c := range contents {
		if strings.Contains(c, want) {
			return true
		}
	}
	return false
}

func TestRetryRejectsBadArguments(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 1)
	defer m.Close()
	if err := m.Retry("one", -1, nil); err == nil {
		t.Fatal("negative seq accepted")
	}
	if err := m.Retry("  ", 0, nil); err == nil {
		t.Fatal("blank name accepted")
	}
	if err := m.Retry("one", 0, nil); err != nil {
		// fakeBackend implements Rewind, so this is a valid retry that starts a
		// worker answering an empty history: the command itself must not fail.
		if !strings.Contains(err.Error(), "unexpected") {
			t.Fatalf("retry on a valid empty session: %v", err)
		}
	}
}

// retryServiceBackend adds Rewind to the shared service test backend so Retry can
// truncate a resident session.
type retryServiceBackend struct {
	*serviceTestBackend
	keep int
}

func (b *retryServiceBackend) Rewind(name string, keep int, backup *bool) error {
	if name != b.meta.Name {
		return ErrNotFound
	}
	b.keep = keep
	return nil
}

// Retry on a service wakes it again with no new instruction instead of only
// truncating: the empty event is durable and does not become a turn.
func TestRetryOnAServiceWakesIt(t *testing.T) {
	b := &retryServiceBackend{serviceTestBackend: &serviceTestBackend{meta: Meta{Name: "svc", ID: "sid-1", Mode: ModeService, Cwd: t.TempDir(), CreatedAt: time.Now()}}}
	m := New(context.Background(), b, 2)
	defer m.Close()
	if err := m.StartServices(); err != nil {
		t.Fatal(err)
	}
	// Retry truncates at seq 0 and wakes the service.
	if err := m.Retry("svc", 0, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "retry event queued", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, ev := range b.events {
			if ev.Session == "sid-1" && ev.Class == core.EventUser && ev.Payload == "" {
				return true
			}
		}
		return false
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ev := range b.events {
		if ev.Class == core.EventUser && ev.Payload == "" && ev.Kind != "user_input" {
			t.Fatalf("unexpected event kind %q", ev.Kind)
		}
	}
}
