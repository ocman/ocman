package model

// GraphTarget is the issue metadata needed to pick a dependency target.
type GraphTarget struct {
	ID        string `json:"id"`
	EpicID    string `json:"epicId"`
	Project   string `json:"project"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"createdAt"`
}
