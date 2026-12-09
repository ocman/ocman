package remote

import (
	"context"
	"fmt"
	"sort"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
)

type archivePageRequest struct {
	Before *state.ArchiveCursor `json:"before,omitempty"`
	Limit  int                  `json:"limit"`
}

// ArchivedInboxPage serves one page of the archive, most recently archived first.
func (s *Server) ArchivedInboxPage(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	if s.inboxStore == nil {
		return nil, status.Error(codes.FailedPrecondition, "Inbox store is unavailable")
	}
	var page archivePageRequest
	if err := unmarshalJSON(req.Payload, &page); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid archive page request")
	}
	if page.Limit < 1 || page.Limit > inboxPageSize {
		return nil, status.Error(codes.InvalidArgument, "invalid archive page size")
	}
	items, err := s.inboxStore.ListArchivedInboxPage(ctx, page.Before, page.Limit+1)
	if err != nil {
		return nil, inboxReadError("archive page", err)
	}
	more := len(items) > page.Limit
	if more {
		items = items[:page.Limit]
	}
	return jsonResp(inboxPage{Items: s.inboxSessionTitles(ctx, items), More: more}, nil)
}

// ArchivedInboxPage reads up to limit archived items after before from one owner.
func (m *Manager) ArchivedInboxPage(ctx context.Context, source string, before *state.ArchiveCursor, limit int) ([]state.InboxItem, bool, error) {
	store, conn, err := m.inboxOwner(source)
	if err != nil {
		return nil, false, err
	}
	if store == nil {
		return conn.archivedInboxPage(ctx, before, limit)
	}
	items, err := store.ListArchivedInboxPage(ctx, before, limit+1)
	if err != nil || len(items) <= limit {
		return items, false, err
	}
	return items[:limit], true, nil
}

func (c *RemoteConn) archivedInboxPage(ctx context.Context, before *state.ArchiveCursor, limit int) ([]state.InboxItem, bool, error) {
	rpcCtx, cancel := context.WithTimeout(ctx, inboxSingleReplyTimeout)
	defer cancel()
	request := archivePageRequest{Before: before, Limit: min(limit, inboxPageSize)}
	for {
		page, err := inboxCall[inboxPage](rpcCtx, c, "ArchivedInboxPage", request)
		switch {
		case status.Code(err) == codes.ResourceExhausted && request.Limit > 1:
			// A shorter page still advances; the hub reads the rest next time.
			request.Limit /= 2
			continue
		case status.Code(err) == codes.Unimplemented:
			return c.legacyArchivedInboxPage(ctx, before, limit)
		case err != nil:
			return nil, false, err
		case page.More && len(page.Items) == 0:
			return nil, false, status.Error(codes.Internal, "remote archive page did not advance")
		}
		return page.Items, page.More, nil
	}
}

// legacyArchivedInboxPage pages an owner that predates ArchivedInboxPage
// from its single-reply archive. It never walks the owner's creation-order
// pages: an archive too large for one reply is reported as permanent, so the
// hub leaves the owner out consistently until it is updated.
func (c *RemoteConn) legacyArchivedInboxPage(ctx context.Context, before *state.ArchiveCursor, limit int) ([]state.InboxItem, bool, error) {
	items, err := c.probeInboxItems(ctx, "ArchivedInboxItems")
	if status.Code(err) == codes.ResourceExhausted {
		return nil, false, fmt.Errorf("%w: %w", state.ErrInboxArchiveTooLarge, err)
	}
	if err != nil {
		return nil, false, err
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ArchivedAt != items[j].ArchivedAt {
			return items[i].ArchivedAt > items[j].ArchivedAt
		}
		return items[i].ID > items[j].ID
	})
	page := make([]state.InboxItem, 0, min(len(items), limit))
	for _, item := range items {
		if !before.Before(item) {
			continue
		}
		if len(page) == limit {
			return page, true, nil
		}
		page = append(page, item)
	}
	return page, false, nil
}
