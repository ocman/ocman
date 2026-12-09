package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	inboxPageSize           = 100
	inboxSingleReplyTimeout = 2 * time.Second
	inboxPagingTimeout      = 12 * time.Second
	boundedInboxProbe       = `{"bounded":true}`
	// Leave room for the protobuf JsonResp field that wraps the JSON array.
	inboxProbePayloadLimit = (4 << 20) - 16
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
		return nil, inboxReadError("page", err)
	}
	more := len(items) > page.Limit
	if more {
		items = items[:page.Limit]
	}
	return jsonResp(inboxPage{Items: s.inboxSessionTitles(ctx, items), More: more}, nil)
}

func (s *Server) boundedInboxReply(ctx context.Context, archived bool) (*pb.JsonResp, error) {
	var before *state.InboxCursor
	titles := map[[2]string]string{}
	payload := []byte{'['}
	for {
		items, err := s.inboxStore.ListInboxItemPage(ctx, archived, before, inboxPageSize)
		if err != nil {
			return nil, inboxReadError("probe", err)
		}
		items = s.enrichInboxTitles(ctx, items, titles)
		for _, item := range items {
			encoded, err := marshalJSON(item)
			if err != nil {
				return nil, status.Error(codes.DataLoss, "could not encode an Inbox item")
			}
			if len(payload)+1+len(encoded)+1 > inboxProbePayloadLimit {
				return nil, status.Error(codes.ResourceExhausted, "Inbox list requires paging")
			}
			if len(payload) > 1 {
				payload = append(payload, ',')
			}
			payload = append(payload, encoded...)
		}
		if len(items) < inboxPageSize {
			return &pb.JsonResp{Payload: append(payload, ']')}, nil
		}
		last := items[len(items)-1]
		before = &state.InboxCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
}

func inboxReadError(operation string, err error) error {
	if st := status.FromContextError(err); st.Code() != codes.Unknown {
		return st.Err()
	}
	// Error messages can contain stored data; log only the cause type and code.
	cause := err
	for errors.Unwrap(cause) != nil {
		cause = errors.Unwrap(cause)
	}
	fields := log.Fields{"operation": operation, "cause_type": fmt.Sprintf("%T", cause)}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		fields["sqlite_code"] = coded.Code()
	}
	log.WithFields(fields).Warn("could not read owner Inbox storage")
	return status.Error(codes.Internal, "could not read Inbox storage")
}

func (c *RemoteConn) listInboxItems(ctx context.Context, archived bool, legacyMethod string) ([]state.InboxItem, error) {
	items, err := c.probeInboxItems(ctx, legacyMethod)
	if status.Code(err) != codes.ResourceExhausted {
		return items, err
	}
	items, pageErr := c.readInboxPages(ctx, archived)
	if status.Code(pageErr) == codes.Unimplemented {
		return nil, err // The old owner cannot serve the oversized list in pages.
	}
	return items, pageErr
}

func (c *RemoteConn) probeInboxItems(ctx context.Context, method string) ([]state.InboxItem, error) {
	ctx, cancel := context.WithTimeout(ctx, inboxSingleReplyTimeout)
	defer cancel()
	return inboxCall[[]state.InboxItem](ctx, c, method, json.RawMessage(boundedInboxProbe))
}

func (c *RemoteConn) readInboxPages(ctx context.Context, archived bool) ([]state.InboxItem, error) {
	ctx, cancel := context.WithTimeout(ctx, inboxPagingTimeout)
	defer cancel()
	request := inboxPageRequest{Archived: archived, Limit: inboxPageSize}
	var items []state.InboxItem
	for {
		page, err := inboxCall[inboxPage](ctx, c, "InboxItemPage", request)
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

// InboxItemPage reads up to limit items older than before from one owner.
func (m *Manager) InboxItemPage(ctx context.Context, source string, archived bool, before *state.InboxCursor, limit int) ([]state.InboxItem, bool, error) {
	store, conn, err := m.inboxOwner(source)
	if err != nil {
		return nil, false, err
	}
	if store == nil {
		return conn.inboxItemPage(ctx, archived, before, limit)
	}
	items, err := store.ListInboxItemPage(ctx, archived, before, limit+1)
	if err != nil || len(items) <= limit {
		return items, false, err
	}
	return items[:limit], true, nil
}

func (c *RemoteConn) inboxItemPage(ctx context.Context, archived bool, before *state.InboxCursor, limit int) ([]state.InboxItem, bool, error) {
	request := inboxPageRequest{Archived: archived, Before: before, Limit: min(limit, inboxPageSize)}
	for {
		page, err := inboxCall[inboxPage](ctx, c, "InboxItemPage", request)
		switch {
		case status.Code(err) == codes.ResourceExhausted && request.Limit > 1:
			// A shorter page still advances; the hub reads the rest next time.
			request.Limit /= 2
			continue
		case status.Code(err) == codes.Unimplemented:
			return c.legacyInboxItemPage(ctx, archived, before, limit)
		case err != nil:
			return nil, false, err
		case page.More && len(page.Items) == 0:
			return nil, false, status.Error(codes.Internal, "remote Inbox page did not advance")
		}
		return page.Items, page.More, nil
	}
}

// legacyInboxItemPage pages an owner that predates InboxItemPage by reading
// its whole list, which that owner could only serve in one reply anyway.
func (c *RemoteConn) legacyInboxItemPage(ctx context.Context, archived bool, before *state.InboxCursor, limit int) ([]state.InboxItem, bool, error) {
	method := "InboxItems"
	if archived {
		method = "ArchivedInboxItems"
	}
	items, err := c.listInboxItems(ctx, archived, method)
	if err != nil {
		return nil, false, err
	}
	page := make([]state.InboxItem, 0, min(len(items), limit))
	for _, item := range items {
		if before != nil && (item.CreatedAt > before.CreatedAt || item.CreatedAt == before.CreatedAt && item.ID >= before.ID) {
			continue
		}
		if len(page) == limit {
			return page, true, nil
		}
		page = append(page, item)
	}
	return page, false, nil
}

func inboxCall[T any](ctx context.Context, c *RemoteConn, method string, args any) (T, error) {
	var out T
	payload, err := c.call(ctx, &pb.CallReq{Method: method}, args)
	if err != nil {
		return out, err
	}
	if err := unmarshalJSON(payload, &out); err != nil {
		var zero T
		return zero, status.Error(codes.DataLoss, "invalid remote Inbox reply")
	}
	return out, nil
}
