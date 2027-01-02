package kicad

const (
	maxWork = 2_000_000_000 // steps
	perByte = 5             // steps for a byte that stays in memory
)

// budget bounds the work on one file. A small file can use the same large symbol or the same long name again and again, and
// what comes out of it has no limit otherwise. No real project comes near.
type budget int

func (b *budget) work(steps int) { *b += budget(steps) }

func (b *budget) keep(bytes int) { b.work(bytes * perByte) }

func (b *budget) over() bool { return *b > maxWork }

func tooMuch() error { return &fault{text: "too much to describe"} }
