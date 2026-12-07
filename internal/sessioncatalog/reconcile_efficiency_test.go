package sessioncatalog

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestLargeInventoryStillRepairsMetadataAndRelationships(t *testing.T) {
	for _, change := range []string{"title", "origin", "parent cleared", "missing parent", "late child", "configuring", "purged", "cycle", "partial source"} {
		t.Run(change, func(t *testing.T) {
			s, _ := openStore(t)
			input := make([]NativeSession, 40)
			for i := range input {
				input[i] = NativeSession{ID: fmt.Sprint(i), ParentID: "0", Directory: "/repo"}
			}
			input[0].ParentID = ""
			if _, err := s.Reconcile(t.Context(), catalogSource(), input); err != nil {
				t.Fatal(err)
			}
			first, err := s.FindBinding(t.Context(), nativeBinding("1"))
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "title":
				input[1].Title = "new title"
			case "origin":
				input[1].Origin, input[1].OriginID = Routine, "routine"
			case "parent cleared":
				input[1].ParentID = ""
			case "missing parent":
				input[1].ParentID = "missing"
			case "late child":
				if _, err := s.db.Exec(`UPDATE session_catalog SET parent_id=NULL WHERE id=?`, first.ID); err != nil {
					t.Fatal(err)
				}
				// The broken child is absent from this inventory but still repaired.
				input = append(input[:1], input[2:]...)
			case "configuring":
				if _, err := s.db.Exec(`UPDATE session_catalog SET creation_state='configuring' WHERE id=?`, first.ID); err != nil {
					t.Fatal(err)
				}
			case "purged":
				if _, err := s.db.Exec(`UPDATE session_catalog SET purged=1 WHERE id=?`, first.ID); err != nil {
					t.Fatal(err)
				}
			case "cycle":
				root, err := s.FindBinding(t.Context(), nativeBinding("0"))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`UPDATE session_catalog SET parent_id=? WHERE id=?`, first.ID, root.ID); err != nil {
					t.Fatal(err)
				}
			case "partial source":
				extra := make([]NativeSession, 50)
				for i := range extra {
					extra[i] = NativeSession{ID: fmt.Sprintf("extra%d", i)}
				}
				if _, err := s.Reconcile(t.Context(), catalogSource(), extra); err != nil {
					t.Fatal(err)
				}
			}
			result, err := s.Reconcile(t.Context(), catalogSource(), input)
			if change == "cycle" {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("cycle accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			after, err := s.Get(t.Context(), first.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "title":
				if after.Title != "new title" {
					t.Fatal("metadata not updated")
				}
			case "origin":
				if after.Origin != Routine || after.OriginID != "routine" {
					t.Fatal("origin not enriched")
				}
			case "parent cleared":
				if after.ParentID != "" || after.NativeParentID != "" {
					t.Fatal("native parent not cleared")
				}
			case "missing parent", "late child":
				if after.ParentID == "" {
					t.Fatal("parent not repaired")
				}
			case "configuring":
				if result.Deferred != 1 || after.CreationState != Configuring {
					t.Fatalf("configuration not preserved: %+v %+v", result, after)
				}
			case "purged":
				if !after.Purged {
					t.Fatal("purged session resurrected")
				}
			}
		})
	}
}

func TestInventoryParentValidation(t *testing.T) {
	for _, tt := range []struct {
		name    string
		parents map[string]string
		valid   bool
	}{
		{"shared", map[string]string{"a": "root", "b": "root", "root": ""}, true},
		{"cycle", map[string]string{"a": "b", "b": "a"}, false},
		{"missing", map[string]string{"a": "missing", "b": ""}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := validInventoryParents(t.Context(), tt.parents, []string{"a", "b"}); got != tt.valid {
				t.Fatalf("valid = %v, want %v", got, tt.valid)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if validInventoryParents(ctx, map[string]string{"a": ""}, []string{"a"}) {
		t.Fatal("cancelled validation succeeded")
	}
}
