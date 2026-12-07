package owned

import (
	"context"
	"io"
)

type globalEventPlatform struct{ *nativePlatform }

func (p *globalEventPlatform) ProxyEvents(_ context.Context, id string, out io.Writer, flush func()) error {
	if id != "" {
		return io.ErrUnexpectedEOF
	}
	_, err := io.WriteString(out, p.events)
	if flush != nil {
		flush()
	}
	return err
}
