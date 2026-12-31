package acpbackend

import (
	"context"
	"slices"

	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// account reads the sign-in's quota through a running agent, most recently used
// first. All sessions share one sign-in, so any of them can answer. Reading
// neither starts an agent nor keeps an idle one alive.
func (b *backend) account(ctx context.Context) (*providerprotocol.Account, error) {
	b.mu.Lock()
	var running []*session
	for _, s := range b.sessions {
		if s.client != nil {
			running = append(running, s)
		}
	}
	slices.SortFunc(running, func(x, y *session) int { return y.used.Compare(x.used) })
	clients := make([]*acpexec.Client, len(running))
	for i, s := range running {
		clients[i] = s.client
	}
	b.mu.Unlock()
	return b.quota.Read(ctx, clients)
}
