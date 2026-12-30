package platforms

import (
	"fmt"
	"sync/atomic"

	log "github.com/sirupsen/logrus"
)

// logTypeFields maps each log field that holds a platform routing ID to the
// field naming its type.
var logTypeFields = map[string]string{
	"platform":         "platform_type",
	"created_platform": "created_platform_type",
}

// LogTypeHook adds the platform type to every log entry naming a platform. The
// routing ID alone can be an opaque connection ID. Install it before hooks that
// write entries, because they only see fields added by earlier hooks.
type LogTypeHook struct{ registry atomic.Pointer[Registry] }

// UseRegistry resolves connection IDs from now on. Until then only built-in
// platform IDs have a known type.
func (h *LogTypeHook) UseRegistry(r *Registry) { h.registry.Store(r) }

func (*LogTypeHook) Levels() []log.Level { return log.AllLevels }

// Fire never replaces a type the caller logged, and omits an unknown one.
func (h *LogTypeHook) Fire(entry *log.Entry) error {
	for field, typeField := range logTypeFields {
		value, ok := entry.Data[field]
		if !ok {
			continue
		}
		if _, exists := entry.Data[typeField]; exists {
			continue
		}
		if kind := h.kind(ID(fmt.Sprint(value))); kind != "" {
			entry.Data[typeField] = string(kind)
		}
	}
	return nil
}

func (h *LogTypeHook) kind(id ID) ID {
	if r := h.registry.Load(); r != nil {
		if kind, ok := r.kinds.Load(id); ok {
			return kind.(ID)
		}
	}
	if _, known := displayNames[id.Base()]; known {
		return id.Base()
	}
	return ""
}

// Kinds returns the type of every ID registered since startup, also of those
// that are gone, such as the platforms of a disconnected remote.
func (r *Registry) Kinds() map[ID]ID {
	out := map[ID]ID{}
	r.kinds.Range(func(id, kind any) bool {
		out[id.(ID)] = kind.(ID)
		return true
	})
	return out
}

// NativeKind is an adapter's platform type, never its routing key.
func NativeKind(p Platform) ID {
	if native, ok := p.(interface{ NativeKind() ID }); ok {
		return native.NativeKind().Base()
	}
	return p.ID().Base()
}
