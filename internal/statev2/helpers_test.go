package statev2

import (
	"testing"
)

func TestInstancesListsOneOwnerPlatform(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second")
	if err := d.RegisterInstance(t.Context(), Instance{ID: "claude", OwnerID: "owner", Platform: "claudecode", SourceKey: "claude"}); err != nil {
		t.Fatal(err)
	}
	got, err := d.Instances(t.Context(), "owner", "opencode")
	if err != nil || len(got) != 2 || got[0].ID != "first" || got[1].ID != "second" {
		t.Fatalf("instances: %+v %v", got, err)
	}
	if _, err := d.Instances(t.Context(), "", "opencode"); err == nil {
		t.Fatal("listed instances without an owner")
	}
	d.Close()
	if _, err := d.Instances(t.Context(), "owner", "opencode"); err == nil {
		t.Fatal("listed instances from a closed store")
	}
}
