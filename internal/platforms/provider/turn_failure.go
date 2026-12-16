package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionfailure"
)

func (a *Adapter) observeTurnFailure(seq uint64, event providerprotocol.Event, record func(context.Context, string, sessionfailure.Failure) error) error {
	if f, ok := sessionfailure.Parse(event.Properties); ok && record != nil {
		if f.EventID == "" {
			f.EventID = fmt.Sprintf("managed:%d:%s", seq, f.Message)
		}
		if f.OccurredAt <= 0 {
			f.OccurredAt = time.Now().UnixMilli()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := record(ctx, string(a.ID()), f); err != nil {
			return a.observationError(event.Type, f.SessionID, err)
		}
	}
	a.mu.Lock()
	a.seq = seq
	a.mu.Unlock()
	return nil
}
