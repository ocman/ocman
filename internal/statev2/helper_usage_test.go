package statev2

import (
	"errors"
	"testing"
)

func helperUsage() HelperUsage {
	return HelperUsage{ID: "ocm_11111111-1111-4111-8111-111111111111", SessionID: "session", Directory: "/project", StartedAt: 100, CompletedAt: 200,
		Models: []HelperModelUsage{{Provider: "p", Model: "m", Cost: 0.5, Input: 7, Output: 3}, {Provider: "p", Model: "small", Cost: 0.25, Input: 1}}}
}

func TestHelperUsageCountsWithoutBecomingASession(t *testing.T) {
	d := openTestDB(t)
	commit(t, d, fixture("first"))
	before, err := d.MetadataPage(t.Context(), "owner", Key{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.RecordHelperUsage(t.Context(), "owner", helperUsage()); err != nil {
		t.Fatal(err)
	}
	projects, err := d.Projects(t.Context(), "owner")
	if err != nil || len(projects) != 1 {
		t.Fatalf("%+v %v", projects, err)
	}
	if p := projects[0]; p.SessionCount != 1 || p.TotalTokensIn != 8 || p.TotalTokensOut != 3 || p.TotalCost != 0.75 {
		t.Fatalf("project = %+v", p)
	}
	// Startup validates this inventory against the session catalogue, which
	// has no entry for a helper.
	after, err := d.MetadataPage(t.Context(), "owner", Key{}, 100)
	if err != nil || len(after) != len(before) {
		t.Fatalf("metadata = %+v, %v", after, err)
	}
	for _, platform := range []string{"opencode", "claudecode"} {
		instances, err := d.Instances(t.Context(), "owner", platform)
		if err != nil {
			t.Fatal(err)
		}
		for _, instance := range instances {
			if instance.ID == HelperInstanceID("owner") {
				t.Fatal("helper usage is listed as a native source")
			}
		}
	}
	if id, err := d.HelperUsageSession(t.Context(), "owner", helperUsage().ID); err != nil || id != "session" {
		t.Fatalf("conversation = %q, %v", id, err)
	}
	if _, err := d.HelperUsageSession(t.Context(), "owner", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestHelperUsageRejectsUnownedAndSkipsEmpty(t *testing.T) {
	d := openTestDB(t)
	if err := d.RecordHelperUsage(t.Context(), "", helperUsage()); err == nil {
		t.Fatal("usage without an owner accepted")
	}
	if err := d.RecordHelperUsage(t.Context(), "owner", HelperUsage{ID: "x", SessionID: "s"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Instance(t.Context(), HelperInstanceID("owner")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a run without usage registered a source: %v", err)
	}
	if err := d.RecordHelperUsage(t.Context(), "owner", helperUsage()); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordHelperUsage(t.Context(), "owner", helperUsage()); !errors.Is(err, ErrConflict) {
		t.Fatalf("one run counted twice: %v", err)
	}
}
