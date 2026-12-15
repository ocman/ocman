package platforms

import "context"

// ConnectionInspection describes a native account without requesting a model,
// logging in or refreshing credentials. Ready includes isolation policy checks.
// Messages and labels must never contain native credential or command output.
type ConnectionInspection struct {
	Ready bool
	// SignInRequired identifies missing credentials before isolation can be verified.
	SignInRequired     bool
	AccountLabel       string
	AuthMode           string
	NativeVersion      string
	IsolationSupported bool
	Message            string
	// Prerequisites are owner-local dependency checks. A failed one means setup,
	// not sign-in, is incomplete.
	Prerequisites []ConnectionPrerequisite
}

type ConnectionPrerequisite struct {
	Label, Detail string
	OK            bool
}

// ConnectionInspector is optional. Legacy machine integrations keep their
// existing behavior and do not gain readiness through subscription usage probes.
type ConnectionInspector interface {
	InspectConnection(context.Context) (ConnectionInspection, error)
}

// ModelCatalogRefresher is optional. An explicit owner-side connection check
// calls it so a model list cached for the adapter's lifetime is read again,
// e.g. after the user signs in or switches account. Routine readiness
// inspection never calls it, so warm catalogs survive inventory reads.
type ModelCatalogRefresher interface {
	RefreshModelCatalog()
}
