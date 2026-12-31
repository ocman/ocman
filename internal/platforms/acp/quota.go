package acpexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// The quota capability and quota/status are unstable in ACP and missing from
// the SDK. See https://agentclientprotocol.com/rfds/quotas-and-limits.
const agentMethodQuotaStatus = "quota/status"

// authRequired is ACP's error code for an agent that needs a sign-in.
const authRequired = -32000

type quotaStatus struct {
	Pools []quotaPool `json:"pools"`
}

type quotaPool struct {
	ID     string       `json:"poolId"`
	Label  string       `json:"label"`
	Meters []quotaMeter `json:"meters"`
}

// quotaMeter keeps optional numbers as pointers: a missing one is unknown,
// never zero or unlimited.
type quotaMeter struct {
	ID          string   `json:"meterId"`
	Label       string   `json:"label"`
	UsedPercent *float64 `json:"usedPercent"`
	Used        *float64 `json:"used"`
	Limit       *float64 `json:"limit"`
	Remaining   *float64 `json:"remaining"`
	Unit        string   `json:"unit"`
	Window      string   `json:"window"`
	ResetsAt    string   `json:"resetsAt"`
}

// advertisesQuota reads agentCapabilities.quota from a raw initialize result.
func advertisesQuota(raw json.RawMessage) bool {
	var info struct {
		Capabilities struct {
			Quota *struct{} `json:"quota"`
		} `json:"agentCapabilities"`
	}
	return json.Unmarshal(raw, &info) == nil && info.Capabilities.Quota != nil
}

// SupportsQuota reports whether the agent advertised account quota.
func (c *Client) SupportsQuota() bool { return c.conn.quota }

// Account reads the quota of the account the agent uses. It needs no session.
// An agent without the capability is platforms.ErrUnsupported, and one that
// needs a sign-in is platforms.ErrNotFound.
func (c *Client) Account(ctx context.Context) (*providerprotocol.Account, error) {
	if !c.SupportsQuota() {
		return nil, platforms.ErrUnsupported
	}
	status, err := acp.SendRequest[quotaStatus](c.conn.conn, ctx, agentMethodQuotaStatus, struct{}{})
	if err != nil {
		var rpc *acp.RequestError
		if errors.As(err, &rpc) && rpc.Code == authRequired {
			return nil, platforms.ErrNotFound
		}
		return nil, fmt.Errorf("ACP quota: %w", err)
	}
	return status.account(), nil
}

// QuotaReader reads account quota through whichever agent processes a
// supervisor already runs. The zero value is ready to use.
type QuotaReader struct{ seen atomic.Bool }

// Read asks the first client that supports quota, in the given order. It never
// starts an agent. While no agent has advertised quota the account is
// platforms.ErrUnsupported, which hides it. Once one has, having none running
// is an ordinary error, so callers keep their last reading and its age.
func (r *QuotaReader) Read(ctx context.Context, clients []*Client) (*providerprotocol.Account, error) {
	for _, c := range clients {
		if c == nil || !c.SupportsQuota() {
			continue
		}
		r.seen.Store(true)
		select {
		case <-c.Done():
			continue
		default:
			return c.Account(ctx)
		}
	}
	if r.seen.Load() {
		return nil, errors.New("no running ACP agent can report quota")
	}
	return nil, platforms.ErrUnsupported
}

// account maps the snapshot to the shape every platform reports. Dollar
// amounts with a limit become budgets; other meters become usage windows.
// Meters without a usable share of a limit, such as a bare credit balance,
// are left out.
func (q quotaStatus) account() *providerprotocol.Account {
	out := &providerprotocol.Account{RateLimits: []providerprotocol.RateLimit{}}
	names := map[string]bool{}
	for _, pool := range q.Pools {
		for _, m := range pool.Meters {
			resets, _ := time.Parse(time.RFC3339, m.ResetsAt)
			if m.Unit == "USD" && positive(m.Limit) {
				if spent, ok := m.spent(); ok {
					budget := platforms.ProviderBudget{ID: pool.ID + "/" + m.ID, Name: meterName(pool, m),
						LimitUSD: *m.Limit, SpentUSD: spent, RemainingUSD: max(0, *m.Limit-spent)}
					if !resets.IsZero() {
						budget.ResetsAt = resets.UTC().Format(time.RFC3339)
					}
					out.Budgets = append(out.Budgets, budget)
					continue
				}
			}
			share, ok := m.share()
			if !ok {
				continue
			}
			limit := providerprotocol.RateLimit{Name: windowName(pool, m, names), Utilization: share}
			if !resets.IsZero() {
				limit.ResetsAt = resets.UnixMilli()
			}
			names[limit.Name] = true
			out.RateLimits = append(out.RateLimits, limit)
		}
	}
	return out
}

func finite(v *float64) bool   { return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0 }
func positive(v *float64) bool { return finite(v) && *v > 0 }

// spent is the amount used of a known limit, in the meter's unit.
func (m quotaMeter) spent() (float64, bool) {
	switch {
	case finite(m.Used):
		return *m.Used, true
	case finite(m.Remaining):
		return max(0, *m.Limit-*m.Remaining), true
	}
	return 0, false
}

// share is the used fraction of the limit, 0..1.
func (m quotaMeter) share() (float64, bool) {
	if finite(m.UsedPercent) {
		return min(1, *m.UsedPercent/100), true
	}
	if positive(m.Limit) {
		if spent, ok := m.spent(); ok {
			return min(1, spent / *m.Limit), true
		}
	}
	return 0, false
}

// windowName gives the first five-hour and weekly window the names Settings
// and usage history know. Others keep the agent's own label, made unique
// because history follows a window by its name. The label starts with the
// period, which is where the pace and forecasts read it.
func windowName(pool quotaPool, m quotaMeter, taken map[string]bool) string {
	name := map[string]string{"PT5H": "five_hour", "P7D": "weekly", "P1W": "weekly"}[m.Window]
	if name != "" && !taken[name] {
		return name
	}
	period := periodLabel(m.Window)
	if name = period + meterName(pool, m); taken[name] {
		name = period + pool.ID + "/" + m.ID
	}
	return name
}

var isoPeriod = regexp.MustCompile(`^P(T?)([1-9]\d*)([DWHM])$`)

// periodLabel turns an ISO 8601 period into a label prefix such as
// "7 days · ". It is empty for a period that is missing or has no such label.
func periodLabel(window string) string {
	if window == "P1M" {
		return "Monthly · "
	}
	match := isoPeriod.FindStringSubmatch(window)
	if match == nil {
		return ""
	}
	n, err := strconv.Atoi(match[2])
	if err != nil {
		return ""
	}
	var unit string
	switch match[1] + match[3] {
	case "D":
		unit = "day"
	case "W":
		n, unit = n*7, "day"
	case "TH":
		unit = "hour"
	case "TM":
		unit = "minute"
	default:
		return ""
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s · ", n, unit)
}

func meterName(pool quotaPool, m quotaMeter) string {
	return strings.TrimSpace(firstNonEmpty(pool.Label, pool.ID) + " " + firstNonEmpty(m.Label, m.ID))
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
