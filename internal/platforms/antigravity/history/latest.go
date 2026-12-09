package antigravityhistory

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"github.com/ocman/ocman/internal/db"
)

// latestChunk is the read size when scanning a transcript backwards.
const latestChunk = 64 << 10

// LatestMessage returns the last user or assistant message of a conversation,
// in the shape HistorySnapshot produces, or nil when it has none. It reads the
// transcript backwards and holds at most one record in memory.
func (i *Index) LatestMessage(ctx context.Context, id string) (*db.Message, error) {
	root, err := i.openRoot()
	if err != nil {
		return nil, indexError(err)
	}
	defer root.Close()
	if _, _, err := i.readMetadata(ctx, root, id); err != nil {
		return nil, err
	}
	path, err := transcriptPath(id)
	if err != nil {
		return nil, indexError(err)
	}
	file, before, err := openRegular(root, path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, indexError(err)
	}
	defer file.Close()
	message, err := lastMessage(ctx, file, before.size, id)
	after, statErr := fileFingerprint(root, path)
	if statErr != nil || before != after {
		return nil, db.ErrHistoryChanged
	}
	if err != nil {
		return nil, err
	}
	return message, nil
}

// lastMessage validates every record it passes with the same rules as a full
// read, so a damaged tail is reported rather than skipped.
func lastMessage(ctx context.Context, file *os.File, size int64, id string) (*db.Message, error) {
	var pending []byte // the start of a record that began in an earlier chunk
	end, final := size, true
	visit := func(line []byte) (*db.Message, error) {
		// The newline ending the last record does not start another one.
		if final {
			final = false
			if len(line) == 0 {
				return nil, nil
			}
		}
		step, err := parseStep(line)
		if err != nil {
			return nil, err
		}
		message, _, err := stepMessage(id, step)
		return message, err
	}
	for end > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := max(0, end-latestChunk)
		chunk := make([]byte, end-start, end-start+int64(len(pending)))
		if _, err := file.ReadAt(chunk, start); errors.Is(err, io.EOF) {
			return nil, db.ErrHistoryChanged
		} else if err != nil {
			return nil, indexError(err)
		}
		data := append(chunk, pending...)
		for {
			cut := bytes.LastIndexByte(data, '\n')
			if cut < 0 {
				break
			}
			message, err := visit(data[cut+1:])
			if message != nil || err != nil {
				return message, err
			}
			data = data[:cut]
		}
		if len(data) > maxRecord {
			return nil, indexError(errors.New("native transcript record too long"))
		}
		pending, end = data, start
	}
	if len(pending) == 0 && final {
		return nil, nil
	}
	return visit(pending)
}
