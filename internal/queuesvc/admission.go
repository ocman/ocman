package queuesvc

import "context"

// WithAdmission fences new queued work while the owning backend drains.
func (s *Service) WithAdmission(begin func(context.Context, string) (func(), error)) *Service {
	s.beginAdmission = begin
	return s
}

// WithDeliveryFence fences each drain from reading the queue head through
// its send and durable dequeue, so the row cannot move to another session in
// between. A fence error leaves the head held without counting a failure.
// Configure once before serving.
func (s *Service) WithDeliveryFence(fence func(ctx context.Context, platform, sessionID string) (func(), error)) *Service {
	s.deliveryFence = fence
	return s
}
