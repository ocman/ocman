package remote

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
)

type inboxItemRequest struct {
	ID string `json:"id"`
}

// InboxItem serves one item by ID so a link can open a message that is not
// on any page the browser has loaded.
func (s *Server) InboxItem(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	if s.inboxStore == nil {
		return nil, status.Error(codes.FailedPrecondition, "Inbox store is unavailable")
	}
	var request inboxItemRequest
	if err := unmarshalJSON(req.Payload, &request); err != nil || request.ID == "" {
		return nil, status.Error(codes.InvalidArgument, "invalid Inbox item request")
	}
	item, found, err := s.inboxStore.GetInboxItem(ctx, request.ID)
	if err != nil {
		return nil, inboxReadError("item", err)
	}
	if !found {
		return nil, status.Error(codes.NotFound, "Inbox item not found")
	}
	return jsonResp(s.inboxSessionTitles(ctx, []state.InboxItem{item})[0], nil)
}

// InboxItem reads one item from its owner. An owner that predates the RPC
// reports ErrInboxItemLookupUnsupported rather than a missing item.
func (m *Manager) InboxItem(ctx context.Context, source, id string) (state.InboxItem, bool, error) {
	store, conn, err := m.inboxOwner(source)
	if err != nil {
		return state.InboxItem{}, false, err
	}
	if store != nil {
		return store.GetInboxItem(ctx, id)
	}
	return conn.inboxItem(ctx, id)
}

func (c *RemoteConn) inboxItem(ctx context.Context, id string) (state.InboxItem, bool, error) {
	item, err := inboxCall[state.InboxItem](ctx, c, "InboxItem", inboxItemRequest{ID: id})
	switch status.Code(err) {
	case codes.OK:
		return item, true, nil
	case codes.NotFound:
		return state.InboxItem{}, false, nil
	case codes.Unimplemented:
		return state.InboxItem{}, false, state.ErrInboxItemLookupUnsupported
	default:
		return state.InboxItem{}, false, err
	}
}
