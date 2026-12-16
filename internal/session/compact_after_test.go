package session

import (
	"errors"
	"testing"
)

// The per-session compaction threshold is persisted in its own nullable column:
// NULL means no override (configured default), 0 means never compact, and a
// positive value is the trigger. It survives reopening the store.
func TestSetCompactAfterRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := openBackend(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(Meta{Name: "one", Role: "devops"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(Meta{Name: "plain", Role: "devops"}); err != nil {
		t.Fatal(err)
	}
	before, err := store.Get("one")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCompactAfter("one", 120000); err != nil {
		t.Fatal(err)
	}
	if err := store.SetCompactAfter("plain", 0); err != nil {
		t.Fatal(err)
	}
	if err := store.SetCompactAfter("missing", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing session: %v", err)
	}
	got, err := store.Get("one")
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta.CompactAfter == nil || *got.Meta.CompactAfter != 120000 {
		t.Fatalf("compact_after = %v", got.Meta.CompactAfter)
	}
	if !got.Meta.UpdatedAt.Equal(before.Meta.UpdatedAt) {
		t.Fatalf("setting compact_after moved updated_at")
	}

	// Reopen to prove it is durable, and List reports it too.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openBackend(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	metas, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*int{}
	for _, m := range metas {
		byName[m.Name] = m.CompactAfter
	}
	if v := byName["one"]; v == nil || *v != 120000 {
		t.Fatalf("List compact_after = %v", v)
	}
	if v := byName["plain"]; v == nil || *v != 0 {
		t.Fatalf("explicit zero lost: %v", v)
	}
	if v := byName["missing"]; v != nil {
		t.Fatalf("unknown session appeared: %v", v)
	}

	// A negative value clears the override back to NULL (the default applies).
	if err := store.SetCompactAfter("one", -1); err != nil {
		t.Fatal(err)
	}
	got, err = store.Get("one")
	if err != nil {
		t.Fatal(err)
	}
	if got.Meta.CompactAfter != nil {
		t.Fatalf("clear left %v", *got.Meta.CompactAfter)
	}
}
