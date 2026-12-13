package sessionplan

type Entry struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
}

// Plan is the current replacement value for a single session-scoped ID.
type Plan struct {
	ID       string  `json:"id"`
	Kind     string  `json:"kind"`
	Entries  []Entry `json:"entries,omitempty"`
	Markdown string  `json:"markdown,omitempty"`
}

type Change struct {
	Plan       Plan  `json:"plan"`
	Removed    bool  `json:"removed,omitempty"`
	ObservedAt int64 `json:"observedAt"`
}
