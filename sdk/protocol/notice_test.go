package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func noticeEvent(raw string) Event {
	return Event{Capability: NoticeCapability.Name, Name: NoticeSetEvent, Data: json.RawMessage(raw)}
}

func TestDecodeNoticeSnapshotRejectsOpenOrUnsafePayloads(t *testing.T) {
	valid := `{"id":"a","tone":"info","title":"A"}`
	wrap := func(notice string) string { return `{"notices":[` + notice + `]}` }
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"notices":null}`, `{"Notices":[]}`, `{"notices":[],"notices":[]}`, `{"notices":[],"pluginId":"org.example.other"}`,
		wrap(`{"ID":"a","tone":"info","title":"A"}`),
		wrap(`{"id":"a","tone":"info","title":"A","url":"https://example.com"}`),
		wrap(`{"id":"a","tone":"info","title":"A","route":"/settings"}`),
		wrap(`{"id":"a","tone":"info","title":"A","body":""}`),
		wrap(`{"id":"a","tone":"info","title":"A","actions":[]}`),
		wrap(`{"id":"a","tone":"info","title":"A","actions":null}`),
		wrap(`{"id":"a","tone":"info","title":"A","startedAt":0}`),
		wrap(`{"id":"a","tone":"info","title":"A","startedAt":-1}`),
		wrap(`{"id":"a","tone":"info","title":"A","startedAt":1.5}`),
		wrap(`{"id":"a","tone":"info","title":"A","startedAt":"1"}`),
		wrap(`{"id":"a","tone":"loud","title":"A"}`),
		wrap(`{"id":"","tone":"info","title":"A"}`),
		wrap(`{"id":"Upper","tone":"info","title":"A"}`),
		wrap(`{"id":"` + strings.Repeat("a", 65) + `","tone":"info","title":"A"}`),
		wrap(`{"id":"a","tone":"info","title":""}`),
		wrap(`{"id":"a","tone":"info","title":" padded"}`),
		wrap(`{"id":"a","tone":"info","title":"` + strings.Repeat("x", NoticeMaxTitle+1) + `"}`),
		wrap(`{"id":"a","tone":"info","title":"A","body":"` + strings.Repeat("x", NoticeMaxBody+1) + `"}`),
		wrap(`{"id":"a","tone":"info","title":"<b>A</b>"}`),
		wrap(`{"id":"a","tone":"info","title":"A","body":"see https://example.com"}`),
		wrap(`{"id":"a","tone":"info","title":"A","body":"line\nbreak"}`),
		wrap(`{"id":"a","tone":"info","title":"A","actions":[{"actionId":"stop","label":"Delete everything"}]}`),
		wrap(`{"id":"a","tone":"info","title":"A","actions":[{"actionId":"stop"},{"actionId":"stop"}]}`),
		wrap(`{"id":"a","tone":"info","title":"A","actions":[{"actionId":"a"},{"actionId":"b"},{"actionId":"c"}]}`),
		wrap(`{"id":"a","tone":"info","title":"A","actions":[{"actionId":"Bad ID"}]}`),
		wrap(valid + `,` + valid),
		wrap(valid + `,{"id":"b","tone":"info","title":"B"},{"id":"c","tone":"info","title":"C"},{"id":"d","tone":"info","title":"D"}`),
		`{"notices":[]}` + strings.Repeat(" ", noticeMaxData),
	} {
		if _, err := DecodeNoticeSnapshot(noticeEvent(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if _, err := DecodeNoticeSnapshot(Event{Capability: NoticeCapability.Name, Name: "add", Data: json.RawMessage(`{"notices":[]}`)}); err == nil {
		t.Error("accepted the wrong event name")
	}
	if _, err := DecodeNoticeSnapshot(Event{Capability: NavBadgeCapability.Name, Name: NoticeSetEvent, Data: json.RawMessage(`{"notices":[]}`)}); err == nil {
		t.Error("accepted the wrong capability")
	}
}

func TestNoticeOptIn(t *testing.T) {
	d := *hello(ModeServe).Hello.Description
	d.Capabilities = append(d.Capabilities, NoticeCapability)
	if d.Validate() == nil {
		t.Fatal("declaration without requested grant accepted")
	}
	d.RequestedGrants = append(d.RequestedGrants, NoticeGrant)
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	grant := []string{NoticeGrant}
	if d.NoticeAllowed(nil) || !d.NoticeAllowed(grant) {
		t.Fatal("notices did not require approval")
	}
	d.Capabilities = nil
	if d.NoticeAllowed(grant) {
		t.Fatal("grant without the capability was accepted")
	}
}

func TestProcessNoticesAreCopiedAndRequireAReadyChild(t *testing.T) {
	p := &Process{ctx: t.Context()}
	p.setNotices([]Notice{{ID: "a", Tone: NoticeToneInfo, Title: "A", Actions: []NoticeAction{{ActionID: "stop"}}}})
	if p.Notices() != nil {
		t.Fatal("notices exposed before the child was ready")
	}
	p.health.Status = "ready"
	got := p.Notices()
	got[0].Actions[0].ActionID = "mutated"
	if p.Notices()[0].Actions[0].ActionID != "stop" {
		t.Fatal("caller mutated the process snapshot")
	}
	p.setNotices(nil)
	if p.Notices() != nil {
		t.Fatal("cleared notices remain")
	}
}

func TestDecodeNoticeSnapshotAcceptsKnownPlacements(t *testing.T) {
	for _, placement := range []string{``, `,"placement":"toast"`, `,"placement":"header"`} {
		raw := `{"notices":[{"id":"a","tone":"info","title":"A"` + placement + `}]}`
		if _, err := DecodeNoticeSnapshot(noticeEvent(raw)); err != nil {
			t.Fatalf("placement %q: %v", placement, err)
		}
	}
	for _, placement := range []string{`,"placement":"footer"`, `,"placement":""`, `,"placement":"Header"`} {
		raw := `{"notices":[{"id":"a","tone":"info","title":"A"` + placement + `}]}`
		if _, err := DecodeNoticeSnapshot(noticeEvent(raw)); err == nil {
			t.Fatalf("placement %q accepted", placement)
		}
	}
}

func TestDecodeNoticeSnapshotAcceptsShortcutsOnHeaderNotices(t *testing.T) {
	decode := func(fields string) error {
		_, err := DecodeNoticeSnapshot(noticeEvent(`{"notices":[{"id":"a","tone":"info","title":"A",` + fields + `}]}`))
		return err
	}
	for _, shortcut := range []string{"Alt+KeyA", "Alt+Shift+KeyH", "Alt+Digit1", "Alt+F12", "Alt+Space"} {
		if err := decode(`"placement":"header","shortcut":"` + shortcut + `"`); err != nil {
			t.Errorf("%s: %v", shortcut, err)
		}
	}
	for _, fields := range []string{
		`"shortcut":"Alt+KeyA"`, `"placement":"toast","shortcut":"Alt+KeyA"`,
		`"placement":"header","shortcut":""`, `"placement":"header","shortcut":"KeyA"`,
		`"placement":"header","shortcut":"Shift+KeyA"`, `"placement":"header","shortcut":"Ctrl+KeyA"`,
		`"placement":"header","shortcut":"Shift+Alt+KeyA"`, `"placement":"header","shortcut":"Alt+Escape"`,
		`"placement":"header","shortcut":"Alt+F13"`, `"placement":"header","shortcut":"Alt+KeyA\n"`,
	} {
		if decode(fields) == nil {
			t.Errorf("accepted %s", fields)
		}
	}
}
