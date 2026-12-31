package queuesvc

import "sync"

// DeliveryReceipts suppresses replay while a delivered or unconfirmed queue
// row awaits a durable update. The owner shares it across in-process backend
// reloads so replacing the queue service does not lose that information.
type DeliveryReceipts struct {
	mu          sync.Mutex
	delivered   map[string]struct{}
	unconfirmed map[string]string
}

func NewDeliveryReceipts() *DeliveryReceipts {
	return &DeliveryReceipts{delivered: map[string]struct{}{}, unconfirmed: map[string]string{}}
}

// WithDeliveryReceipts shares delivery receipts with later service instances.
// Configure it before serving.
func (s *Service) WithDeliveryReceipts(receipts *DeliveryReceipts) *Service {
	if receipts != nil {
		s.receipts = receipts
	}
	return s
}

func (r *DeliveryReceipts) setDelivered(id string, delivered bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if delivered {
		r.delivered[id] = struct{}{}
	} else {
		delete(r.delivered, id)
	}
}

func (r *DeliveryReceipts) isDelivered(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.delivered[id]
	return ok
}

func (r *DeliveryReceipts) setUnconfirmed(id, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unconfirmed[id] = reason
}

func (r *DeliveryReceipts) clearUnconfirmed(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.unconfirmed, id)
}

func (r *DeliveryReceipts) unconfirmedReason(id string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reason, ok := r.unconfirmed[id]
	return reason, ok
}
