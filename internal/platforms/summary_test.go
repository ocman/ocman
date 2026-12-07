package platforms

import (
	"context"
)

type detailOnlyPlatform struct {
	Platform
	detail *SessionDetail
	err    error
	calls  int
}

func (p *detailOnlyPlatform) Session(context.Context, string, int, int) (*SessionDetail, error) {
	p.calls++
	return p.detail, p.err
}
