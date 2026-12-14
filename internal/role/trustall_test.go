package role

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
)

// refusingPrompter fails the test if it is asked anything: a run with TrustAll set
// must grant every confirmation without reaching the user.
type refusingPrompter struct{ t *testing.T }

func (p refusingPrompter) Ask(string) (string, error) {
	p.t.Fatal("TrustAll asked a question")
	return "", nil
}

func (p refusingPrompter) Confirm(string) (bool, error) {
	p.t.Fatal("TrustAll prompted for confirmation")
	return false, nil
}

// A debugging run skips every confirmation: a command, a path change, a custom
// tool, and an untrusted read. Each site asks a different question, so each is
// checked rather than trusting one shared helper.
func TestTrustAllSkipsEveryConfirmation(t *testing.T) {
	rt := &Runtime{TrustAll: true, Prompter: refusingPrompter{t}, Observer: &fakeObserver{}, Logger: nopLogger{}}

	choice, err := confirmCommand(rt, "Run rm -rf build?", []string{"rm"})
	if err != nil || choice == core.TrustDeny {
		t.Fatalf("command = (%v, %v), want a grant", choice, err)
	}
	choice, err = confirmPath(rt, "Change ./out.txt?", ".")
	if err != nil || choice == core.TrustDeny {
		t.Fatalf("path = (%v, %v), want a grant", choice, err)
	}
	choice, err = confirmTool(rt, "Run tool fetch?", []string{"fetch"}, true, true)
	if err != nil || choice == core.TrustDeny {
		t.Fatalf("tool = (%v, %v), want a grant", choice, err)
	}
}

// The read confirmation is gated on confirm_read, which is off by default; with a
// run-wide skip it must stay silent even when the configuration asks.
func TestTrustAllSkipsTheReadConfirmation(t *testing.T) {
	rt := &Runtime{TrustAll: true, Prompter: refusingPrompter{t}, Observer: &fakeObserver{}, Logger: nopLogger{}}
	path := writeTemp(t, "secret\n")
	cfg := &config.UserConfig{ConfirmRead: true}
	raw, err := json.Marshal(readPayload{Path: onePath(path)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runRead(context.Background(), cfg, rt, "r", raw); err != nil {
		t.Fatalf("runRead: %v", err)
	}
}

// /trust-all reports its state when asked without an argument, and the toggle is
// what the report and every confirmation read.
func TestTrustAllCommandReportsAndToggles(t *testing.T) {
	obs := &fakeObserver{}
	c := &conversation{rt: &Runtime{Observer: obs}, cfg: &config.UserConfig{}}
	last := func() string {
		if len(obs.outputs) == 0 {
			return ""
		}
		return obs.outputs[len(obs.outputs)-1]
	}
	if _, _ = runTrustAll(c, nil); !strings.Contains(last(), "skip all confirmations: off") {
		t.Fatalf("initial report = %q, want off", last())
	}
	runTrustAll(c, []string{"on"})
	if !strings.Contains(last(), "granted without asking") {
		t.Fatalf("enabling said %q", last())
	}
	if !c.rt.TrustAll {
		t.Fatal("the toggle did not reach the runtime")
	}
	runTrustAll(c, []string{"off"})
	if !strings.Contains(last(), "asked again") {
		t.Fatalf("disabling said %q", last())
	}
	if c.rt.TrustAll {
		t.Fatal("the toggle did not clear")
	}
	if err := checkOnOff([]string{"maybe"}); err == nil {
		t.Fatal("an unknown argument was accepted")
	}
}
