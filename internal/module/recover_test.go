package module

import (
	"fmt"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
)

func TestRecoveredPanicValueIsNotLogged(t *testing.T) {
	hook := test.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	RunWithRecover("fixture", func() { panic("a user's prompt") })
	entry := hook.LastEntry()
	if entry == nil || entry.Data["loop"] != "fixture" || entry.Data["stack"] == "" || entry.Data["type"] != "string" || entry.Data["panic"] != nil {
		t.Fatalf("entry = %+v", entry)
	}
	delete(entry.Data, "stack")
	if text := fmt.Sprint(entry.Message, entry.Data); len(text) == 0 || text != fmt.Sprint(entry.Message, log.Fields{"loop": "fixture", "type": "string"}) {
		t.Fatalf("logged %s", text)
	}
}
