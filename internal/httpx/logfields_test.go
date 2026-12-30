package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestLogFieldsWithoutCarrier(t *testing.T) {
	w := httptest.NewRecorder()
	AddLogFields(w, log.Fields{"session_id": "s1"}) // must not panic
	if got := LogEntry(w).Data; len(got) != 0 {
		t.Fatalf("fields = %v", got)
	}
}

func TestLogFieldsKeepKnownValues(t *testing.T) {
	w := WithRequestLog(t.Context(), httptest.NewRecorder())
	AddLogFields(w, log.Fields{"session_id": "s1", "platform": "a"})
	AddLogFields(w, log.Fields{"session_id": "", "platform": "b", "error": nil})
	got := LogEntry(w).Data
	if len(got) != 2 || got["session_id"] != "s1" || got["platform"] != "b" {
		t.Fatalf("fields = %v", got)
	}
}

func TestUnavailableNamesCauseWithoutMiddleware(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	cause := errors.New("machine disconnected")
	w := WithRequestLog(t.Context(), httptest.NewRecorder())
	AddLogFields(w, log.Fields{"session_id": "s1"})
	Unavailable(w, cause, "owner unavailable")
	entry := hook.LastEntry()
	if entry == nil {
		t.Fatal("nothing logged")
	}
	if logged, _ := entry.Data[log.ErrorKey].(error); !errors.Is(logged, cause) || entry.Data["session_id"] != "s1" {
		t.Fatalf("entry = %+v", entry)
	}
	hook.Reset()
	Unavailable(w, context.Canceled, "owner unavailable")
	if len(hook.AllEntries()) != 0 {
		t.Fatalf("cancellation logged: %v", hook.AllEntries())
	}
}

func TestURLOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://user:SECRET@relay.example:8443/x?token=SECRET#k": "https://relay.example:8443",
		"http://relay.example": "http://relay.example",
		"SECRET":               "invalid",
		"https://a b/%zz":      "invalid",
	} {
		if got := URLOrigin(raw); got != want {
			t.Errorf("URLOrigin(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestFail(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	cause := errors.New("database is locked")
	rec := httptest.NewRecorder()
	w := WithRequestLog(t.Context(), rec)
	AddLogFields(w, log.Fields{"session_id": "s1"})
	Fail(w, "unlinking PR", cause, "Could not unlink PR", http.StatusInternalServerError)
	entry := hook.LastEntry()
	if entry == nil {
		t.Fatal("nothing logged")
	}
	logged, _ := entry.Data[log.ErrorKey].(error)
	if entry.Message != "unlinking PR" || entry.Data["session_id"] != "s1" || !errors.Is(logged, cause) {
		t.Fatalf("entry = %+v", entry)
	}
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != "Could not unlink PR\n" {
		t.Fatalf("response = %d %q", rec.Code, rec.Body)
	}
	hook.Reset()
	rec = httptest.NewRecorder()
	Fail(rec, "unlinking PR", context.Canceled, "Could not unlink PR", http.StatusInternalServerError)
	if rec.Code != 499 || len(hook.AllEntries()) != 0 {
		t.Fatalf("cancellation = %d %v", rec.Code, hook.AllEntries())
	}
}
