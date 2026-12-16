package v1map

import (
	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/sessionfailure"
)

func (m *Mapper) turnFailure(r *Result, p obj) {
	f, ok := sessionfailure.Parse(mustMarshal(p))
	if !ok || f.EventID == "" || f.OccurredAt <= 0 {
		return
	}
	msg, part := convevents.TurnFailureEntries(f)
	m.emit(r, convevents.MessageUpserted{Message: msg},
		convevents.PartUpserted{Part: convevents.Part{Part: part}, Final: true})
}
