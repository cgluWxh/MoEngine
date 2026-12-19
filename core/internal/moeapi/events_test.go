package moeapi

import (
	"errors"
	"testing"
)

func TestScopedChangesAndCutoff(t *testing.T) {
	s := NewStores(t.TempDir())
	defer s.Close()
	k := NewKV(s)
	ctx := t.Context()
	mine, off := s.events.subscribe("demo", 1, false)
	defer off()
	member, off := s.events.subscribe("demo", 2, true)
	defer off()
	other, off := s.events.subscribe("other", 1, true)
	defer off()
	e, err := k.Put(ctx, "demo", 1, "k/a", []byte(`1`), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = k.Put(ctx, "demo", 1, "k/a", []byte(`2`), -1); !errors.Is(err, ErrVersionMismatch) {
		t.Fatal(err)
	}
	if _, err = k.Put(ctx, "demo", 0, "secret", []byte(`1`), 0); err != nil {
		t.Fatal(err)
	}
	if len(mine) != 1 || len(member) != 1 || len(other) != 0 || (<-mine).Key != "k/a" || (<-member).Scope != "app" {
		t.Fatal("wrong delivery")
	}
	if items, _, err := k.ListAfter(ctx, "demo", 1, "k/", "", 1, true, e.UpdatedAt); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	if items, _, err := k.ListAfter(ctx, "demo", 1, "k/", "", 1, true, e.UpdatedAt-1); err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if err = k.Delete(ctx, "demo", 1, "k/a", 0); err != nil || len(mine) != 1 || (<-mine).Op != "delete" {
		t.Fatal("missing delete", err)
	}
	for range 33 {
		s.events.publish("demo", 1, change{Type: "topic", Topic: "test"})
	}
	if len(mine) != 1 || (<-mine).Type != "sync" {
		t.Fatal("slow reader must resync")
	}
}
