package autoapprove

import (
	"context"

	log "github.com/sirupsen/logrus"
)

type judgeLogKey struct{}

// withJudgeLog names the permission under review in everything its judge logs.
// Judges only receive the request itself, so the identity travels in ctx.
func withJudgeLog(ctx context.Context, fields log.Fields) context.Context {
	return context.WithValue(ctx, judgeLogKey{}, fields)
}

func judgeLog(ctx context.Context) *log.Entry {
	fields, _ := ctx.Value(judgeLogKey{}).(log.Fields)
	return log.WithContext(ctx).WithFields(fields)
}

func logInvalidVerdict(ctx context.Context, valid bool) {
	if !valid {
		judgeLog(ctx).Warn("auto-approve judge: could not parse verdict, defaulting to unsafe")
	}
}
