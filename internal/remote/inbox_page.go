package remote

import (
	"context"

	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const inboxPageSize = 100

type inboxPageRequest struct {
	Archived bool               `json:"archived"`
	Before   *state.InboxCursor `json:"before,omitempty"`
	Limit    int                `json:"limit"`
}

type inboxPage struct {
	Items []state.InboxItem `json:"items"`
	More  bool              `json:"more"`
}

func (s *Server) InboxItemPage(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	if s.inboxStore == nil {
		return nil, status.Error(codes.FailedPrecondition, "Inbox store is unavailable")
	}
	var page inboxPageRequest
	if err := unmarshalJSON(req.Payload, &page); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid Inbox page request")
	}
	if page.Limit < 1 || page.Limit > inboxPageSize {
		return nil, status.Error(codes.InvalidArgument, "invalid Inbox page size")
	}
	items, err := s.inboxStore.ListInboxItemPage(ctx, page.Archived, page.Before, page.Limit+1)
	if err != nil {
		return nil, err
	}
	more := len(items) > page.Limit
	if more {
		items = items[:page.Limit]
	}
	return jsonResp(inboxPage{Items: s.inboxSessionTitles(ctx, items), More: more}, nil)
}

func (c *RemoteConn) listInboxItems(ctx context.Context, archived bool, legacyMethod string) ([]state.InboxItem, error) {
	request := inboxPageRequest{Archived: archived, Limit: inboxPageSize}
	var items []state.InboxItem
	for {
		page, err := hostCall[inboxPage](ctx, c, "InboxItemPage", request)
		switch {
		case status.Code(err) == codes.Unimplemented && request.Before == nil:
			// Older owners ignore paging; keep their original list operation working.
			return hostCall[[]state.InboxItem](ctx, c, legacyMethod, nil)
		case status.Code(err) == codes.ResourceExhausted && request.Limit > 1:
			// A page with unusually long messages may still exceed the gRPC cap.
			// Retry from the same cursor without truncating message bodies.
			request.Limit /= 2
			continue
		case err != nil:
			return nil, err
		}
		items = append(items, page.Items...)
		if !page.More {
			return items, nil
		}
		if len(page.Items) == 0 {
			return nil, status.Error(codes.Internal, "remote Inbox page did not advance")
		}
		last := page.Items[len(page.Items)-1]
		next := state.InboxCursor{CreatedAt: last.CreatedAt, ID: last.ID}
		if request.Before != nil && *request.Before == next {
			return nil, status.Error(codes.Internal, "remote Inbox page did not advance")
		}
		request.Before = &next
	}
}
