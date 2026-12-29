package prworkflow

import (
	"errors"
	"net/http"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/httpx"
)

var (
	errNoOwner          = errors.New("owner unavailable")
	errForgeUnavailable = errors.New("forge unavailable")
	errUpstreamNotFound = errors.New("upstream not found")
)

// forgeFailed answers a failure that may come from a forge or its git remote.
// Their error text can hold credentials, so only its class is logged.
func forgeFailed(w http.ResponseWriter, operation string, err error, rl forge.RateLimit, message string) {
	if httpx.WriteCancellation(w, operation, err) {
		return
	}
	fields := log.Fields{"rate_limited": rl.Limited, "stale": rl.Stale}
	if err != nil {
		fields["cause"] = forgehttp.FailureCause(err)
	}
	var response *forgehttp.ResponseError
	if errors.As(err, &response) {
		fields["upstream_status"] = response.Status
	}
	for _, known := range []error{errNoOwner, errForgeUnavailable, errUpstreamNotFound, forge.ErrRateLimited, forge.ErrUnauthenticated} {
		if errors.Is(err, known) {
			fields[log.ErrorKey] = known
		}
	}
	httpx.LogEntry(w).WithFields(fields).Warn(operation)
	http.Error(w, message, http.StatusBadGateway)
}

func logTarget(w http.ResponseWriter, t Target) {
	httpx.AddLogFields(w, log.Fields{"platform": t.Platform, "session_id": t.SessionID, "execution_session_id": t.Execution, "remote_id": t.RemoteID, "directory": t.Directory})
}

func logPR(w http.ResponseWriter, remote forge.Remote, number int) {
	httpx.AddLogFields(w, log.Fields{"forge_host": remote.Host, "repo": remote.Repo, "number": number})
}
