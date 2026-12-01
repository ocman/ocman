package remote

import (
	"context"
	"time"

	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	inboxPageSize           = 100
	inboxSingleReplyTimeout = 2 * time.Second
	inboxPagingTimeout      = 12 * time.Second
)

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
	fastCtx, cancel := context.WithTimeout(ctx, inboxSingleReplyTimeout)
	items, err := hostCall[[]state.InboxItem](fastCtx, c, legacyMethod, nil)
	cancel()
	if status.Code(err) != codes.ResourceExhausted {
		return items, err
	}
	pageCtx, cancel := context.WithTimeout(ctx, inboxPagingTimeout)
	defer cancel()
	items, pageErr := c.readInboxPages(pageCtx, archived)
	if status.Code(pageErr) == codes.Unimplemented {
		return nil, err // The old owner cannot serve the oversized list in pages.
	}
	return items, pageErr
}

func (c *RemoteConn) readInboxPages(ctx context.Context, archived bool) ([]state.InboxItem, error) {
	request := inboxPageRequest{Archived: archived, Limit: inboxPageSize}
	var items []state.InboxItem
	for {
		page, err := hostCall[inboxPage](ctx, c, "InboxItemPage", request)
		switch {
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
		if request.Before != nil && (next.CreatedAt > request.Before.CreatedAt ||
			next.CreatedAt == request.Before.CreatedAt && next.ID >= request.Before.ID) {
			return nil, status.Error(codes.Internal, "remote Inbox page did not advance")
		}
		request.Before = &next
	}
}
