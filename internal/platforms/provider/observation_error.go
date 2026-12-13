package provider

import (
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
)

var lastObservationWarning atomic.Int64

func (a *Adapter) observationError(kind, id string, err error) error {
	now := time.Now().UnixNano()
	last := lastObservationWarning.Load()
	if now-last >= int64(time.Minute) && lastObservationWarning.CompareAndSwap(last, now) {
		log.WithError(err).WithFields(log.Fields{"event": kind, "native_session_id": id, "platform": a.ID()}).Warn("Provider observation was not stored; retrying before advancing the cursor")
	}
	return err
}
