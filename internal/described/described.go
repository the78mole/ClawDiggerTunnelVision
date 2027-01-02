// Package described has the reviewer's guide as the engine writes it. The worker checks it, and the publisher reads it.
package described

// Guide of the small model.
type Guide struct {
	Summary string  `json:"summary"`
	Parts   []Part  `json:"parts"`
	Cut     bool    `json:"cut"` // whether it covers only the first part of the change
	Model   string  `json:"model"`
	Dollars float64 `json:"dollars"`
	Usage   Usage   `json:"usage"`
}

// Part of a change, in the order in which it is best read.
type Part struct {
	Title string   `json:"title"`
	Text  string   `json:"text"`
	Files []string `json:"files"`
}

// Usage in tokens.
type Usage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheWrite int64 `json:"cache_write"`
	CacheRead  int64 `json:"cache_read"`
	Calls      int64 `json:"calls"`
}

// Plus another one.
func (u Usage) Plus(other Usage) Usage {
	return Usage{u.Input + other.Input, u.Output + other.Output, u.CacheWrite + other.CacheWrite, u.CacheRead + other.CacheRead, u.Calls + other.Calls}
}
