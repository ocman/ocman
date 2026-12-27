package notifications

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// maxPayload leaves room for encryption within the 4096-byte push limit.
const maxPayload = 3500

// observation is what the last complete snapshot can tell about sent alerts.
type observation struct {
	active map[string]bool // tags that still need attention
	owners []string        // platforms the snapshot covered
}

// resolved reports whether an alert no longer needs attention. An alert whose
// owner was not covered, such as a disconnected remote, is unknown instead.
func (o *observation) resolved(tag string) bool {
	return !o.active[tag] && slices.ContainsFunc(o.owners, func(owner string) bool {
		return strings.HasPrefix(tag, "ocman:"+owner+":")
	})
}

func (m *Module) owners() []string {
	if m.d.Owners == nil {
		return nil
	}
	return m.d.Owners()
}

// observe records a complete snapshot. Only owners present both before and
// after the read count: one that came or went during it may be missing rows.
func (m *Module) observe(candidates []Candidate, before []string) {
	after := m.owners()
	o := &observation{active: make(map[string]bool, len(candidates))}
	for _, owner := range before {
		if slices.Contains(after, owner) {
			o.owners = append(o.owners, owner)
		}
	}
	for _, c := range candidates {
		o.active[c.Notification.Tag] = true
	}
	m.observed.Store(o)
}

// payload adds the device's resolved alerts to a queued one. Browsers require
// a visible alert for every push, so an alert can only be withdrawn along with
// the next one. The newest come first; those that do not fit are left out.
func (m *Module) payload(ctx context.Context, d delivery) ([]byte, error) {
	var n Notification
	if err := json.Unmarshal([]byte(d.payload), &n); err != nil {
		return nil, err
	}
	n.SentAt = time.Now().UnixMilli()
	if o := m.observed.Load(); o != nil {
		tags, err := m.store.tags(ctx, d.endpoint)
		if err != nil {
			return nil, err
		}
		base, err := json.Marshal(n)
		if err != nil {
			return nil, err
		}
		size := len(base) + len(`,"resolved":[]`)
		for _, tag := range tags {
			if tag == n.Tag || !o.resolved(tag) {
				continue
			}
			encoded, err := json.Marshal(tag)
			if err != nil {
				return nil, err
			}
			if size += len(encoded) + 1; size > maxPayload {
				break
			}
			n.Resolved = append(n.Resolved, tag)
		}
	}
	return json.Marshal(n)
}

// tags lists the alerts queued for a device within the receipt retention,
// newest first.
func (s *store) tags(ctx context.Context, endpoint string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT json_extract(payload,'$.tag') AS tag FROM push_delivery
	 WHERE endpoint=? AND tag<>'' GROUP BY tag ORDER BY max(created_at) DESC`, endpoint)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return nil, err
		}
		out = append(out, tag)
	}
	return out, rows.Err()
}
