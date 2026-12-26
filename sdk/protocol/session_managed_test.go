package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func managedDescription(grants ...string) Description {
	d := sessionDescription()
	d.Capabilities = []Capability{ManagedSessionCapability}
	d.RequestedGrants = append([]string{SessionRunGrant}, grants...)
	return d
}

func TestManagedGrantDeclaration(t *testing.T) {
	if err := managedDescription(sessionManagedGrants...).Validate(); err != nil {
		t.Fatalf("rejected conforming description: %v", err)
	}
	for _, grant := range sessionManagedGrants {
		d := managedDescription(SessionControlGrant, grant)
		d.RequestedGrants = slices.Compact(d.RequestedGrants)
		d.Capabilities = []Capability{ChildSessionCapability}
		if d.Validate() == nil {
			t.Errorf("%s accepted on session 1.9", grant)
		}
	}
	if managedDescription(SessionPermissionsGrant).Validate() == nil {
		t.Error("session.permissions accepted without session.control")
	}
}

func TestManagedRunParamsValidation(t *testing.T) {
	rule := SessionPermissionRule{Permission: "bash", Pattern: "*", Action: "allow"}
	tree := &SessionWorktree{Branch: "feature/a", BaseRef: "origin/main"}
	valid := SessionRunParams{Prompt: "go", ProjectID: "project-a", Worktree: tree, PermissionRules: []SessionPermissionRule{rule}}
	if err := valid.Validate(); err != nil {
		t.Fatalf("rejected valid run: %v", err)
	}
	for name, change := range map[string]func(*SessionRunParams){
		"option as branch":      func(p *SessionRunParams) { p.Worktree = &SessionWorktree{Branch: "--detach"} },
		"option as base":        func(p *SessionRunParams) { p.Worktree = &SessionWorktree{Branch: "a", BaseRef: "-f"} },
		"empty branch":          func(p *SessionRunParams) { p.Worktree = &SessionWorktree{} },
		"space in branch":       func(p *SessionRunParams) { p.Worktree = &SessionWorktree{Branch: "a b"} },
		"worktree with subpath": func(p *SessionRunParams) { p.Subpath = "packages/app" },
		"private workspace":     func(p *SessionRunParams) { p.ProjectID, p.WorkspaceID, p.NoTools, p.PermissionRules = "", "w", true, nil },
		"rules in workspace": func(p *SessionRunParams) {
			p.ProjectID, p.WorkspaceID, p.ReadOnly, p.Subpath, p.Worktree = "", "w", true, "s", nil
		},
		"rules with profile":  func(p *SessionRunParams) { p.PermissionProfile = "read-only" },
		"rules with no tools": func(p *SessionRunParams) { p.NoTools = true },
		"unknown action": func(p *SessionRunParams) {
			p.PermissionRules = []SessionPermissionRule{{Permission: "bash", Pattern: "*", Action: "always"}}
		},
		"empty pattern": func(p *SessionRunParams) {
			p.PermissionRules = []SessionPermissionRule{{Permission: "bash", Action: "allow"}}
		},
		"long pattern": func(p *SessionRunParams) {
			p.PermissionRules = []SessionPermissionRule{{Permission: "bash", Pattern: strings.Repeat("a", SessionMaxRuleBytes+1), Action: "allow"}}
		},
		"too many rules": func(p *SessionRunParams) {
			p.PermissionRules = slices.Repeat([]SessionPermissionRule{rule}, SessionMaxRules+1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := valid
			change(&p)
			if p.Validate() == nil {
				t.Fatalf("accepted %+v", p)
			}
		})
	}
}

func TestManagedRunNeedsVersionAndItsOwnGrant(t *testing.T) {
	worktree := SessionRunParams{Prompt: "go", Worktree: &SessionWorktree{Branch: "feature"}}
	rules := SessionRunParams{Prompt: "go", PermissionRules: []SessionPermissionRule{{Permission: "bash", Pattern: "*", Action: "ask"}}}
	for _, tc := range []struct {
		name   string
		params SessionRunParams
		wire   Version
		grants []string
		want   ErrorCategory
	}{
		{"worktree on old wire", worktree, ChildSessionCapability.Version, []string{SessionWorktreeGrant}, ErrorInvalidArgument},
		{"rules on old wire", rules, ChildSessionCapability.Version, []string{SessionRulesGrant}, ErrorInvalidArgument},
		{"worktree with rules grant", worktree, ManagedSessionCapability.Version, []string{SessionRulesGrant}, ErrorPermissionDenied},
		{"rules with worktree grant", rules, ManagedSessionCapability.Version, []string{SessionWorktreeGrant}, ErrorPermissionDenied},
		{"worktree", worktree, ManagedSessionCapability.Version, []string{SessionWorktreeGrant}, ""},
		{"rules", rules, ManagedSessionCapability.Version, []string{SessionRulesGrant}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Everything is requested; only tc.grants are approved.
			h := &sessionHarness{description: managedDescription(sessionManagedGrants...), grants: append([]string{SessionRunGrant}, tc.grants...), project: "/repo"}
			call := sessionRunEvent(t, tc.params)
			call.Version = tc.wire
			_, err := h.broker().Run(t.Context(), h.description.ID, call)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertWire(t, err, tc.want)
		})
	}
}

type recordingControl struct {
	calls  []string
	during func()
	err    error
}

func (r *recordingControl) Status(_ context.Context, plugin, run string) (SessionStatus, error) {
	r.calls = append(r.calls, "status "+plugin+" "+run)
	if r.during != nil {
		r.during()
	}
	return SessionStatus{SessionID: "ses", State: "busy", NeedsUser: true, Permissions: []SessionPermission{{ID: "per", Permission: "bash"}}}, r.err
}

func (r *recordingControl) Abort(_ context.Context, plugin, run string) error {
	r.calls = append(r.calls, "abort "+plugin+" "+run)
	return r.err
}

func (r *recordingControl) Respond(_ context.Context, plugin, run, id, reply string) error {
	r.calls = append(r.calls, "respond "+plugin+" "+run+" "+id+" "+reply)
	return r.err
}

func controlCall(method, params string) Call {
	return Call{OperationID: "op", Capability: "session", Version: ManagedSessionCapability.Version, Method: method, Params: json.RawMessage(params)}
}

func TestSessionControlAdmission(t *testing.T) {
	const run, respond = `{"run":"build-1"}`, `{"run":"build-1","permissionId":"per","reply":"once"}`
	control := []string{SessionRunGrant, SessionControlGrant}
	all := append(slices.Clone(control), SessionPermissionsGrant)
	for _, tc := range []struct {
		name   string
		call   Call
		grants []string
		want   ErrorCategory
		called string
	}{
		{"status", controlCall("status", run), control, "", "status org.example.run build-1"},
		{"abort", controlCall("abort", run), control, "", "abort org.example.run build-1"},
		{"respond", controlCall("respond", respond), all, "", "respond org.example.run build-1 per once"},
		{"status without grant", controlCall("status", run), []string{SessionRunGrant}, ErrorPermissionDenied, ""},
		{"abort without run grant", controlCall("abort", run), []string{SessionControlGrant}, ErrorPermissionDenied, ""},
		{"respond without permissions grant", controlCall("respond", respond), control, ErrorPermissionDenied, ""},
		{"standing approval", controlCall("respond", `{"run":"build-1","permissionId":"per","reply":"always"}`), all, ErrorInvalidArgument, ""},
		{"respond without prompt", controlCall("respond", run), all, ErrorInvalidArgument, ""},
		{"abort with reply", controlCall("abort", respond), all, ErrorInvalidArgument, ""},
		{"session instead of run", controlCall("abort", `{"sessionId":"ses"}`), all, ErrorInvalidArgument, ""},
		{"no run", controlCall("status", `{}`), all, ErrorInvalidArgument, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &sessionHarness{description: managedDescription(SessionControlGrant, SessionPermissionsGrant), grants: tc.grants, project: "/repo"}
			b, host := h.broker(), new(recordingControl)
			b.Controls = host
			_, err := b.Control(t.Context(), h.description.ID, tc.call)
			if tc.want != "" {
				assertWire(t, err, tc.want)
			} else if err != nil {
				t.Fatal(err)
			}
			if strings.Join(host.calls, ",") != tc.called {
				t.Fatalf("host calls %q, want %q", host.calls, tc.called)
			}
		})
	}
	h := &sessionHarness{description: managedDescription(SessionControlGrant), grants: control, project: "/repo"}
	old := controlCall("status", run)
	old.Version = ChildSessionCapability.Version
	_, err := h.broker().Control(t.Context(), h.description.ID, old)
	assertWire(t, err, ErrorNotFound)
	if _, err := h.broker().Control(t.Context(), h.description.ID, controlCall("status", run)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("host without controls: %v", err)
	}
}

func TestSessionStatusHidesPromptsAndRechecksGrants(t *testing.T) {
	h := &sessionHarness{description: managedDescription(SessionControlGrant, SessionPermissionsGrant), project: "/repo"}
	b, host := h.broker(), new(recordingControl)
	b.Controls = host
	for _, withPrompts := range []bool{false, true} {
		h.grants = []string{SessionRunGrant, SessionControlGrant}
		if withPrompts {
			h.grants = append(h.grants, SessionPermissionsGrant)
		}
		got, err := b.Control(t.Context(), h.description.ID, controlCall("status", `{"run":"build-1"}`))
		status, ok := got.(SessionStatus)
		if err != nil || !ok || !status.NeedsUser || (len(status.Permissions) == 1) != withPrompts {
			t.Fatalf("prompts granted=%v: %+v %v", withPrompts, got, err)
		}
	}
	host.during = func() { h.grants = []string{SessionRunGrant} }
	got, err := b.Control(t.Context(), h.description.ID, controlCall("status", `{"run":"build-1"}`))
	assertWire(t, err, ErrorPermissionDenied)
	if got != nil {
		t.Fatalf("revoked status returned %+v", got)
	}
	h.grants, host.during, host.err = []string{SessionRunGrant, SessionControlGrant}, nil, &WireError{Category: ErrorNotFound}
	_, err = b.Control(t.Context(), h.description.ID, controlCall("status", `{"run":"build-1"}`))
	assertWire(t, err, ErrorNotFound)
}
