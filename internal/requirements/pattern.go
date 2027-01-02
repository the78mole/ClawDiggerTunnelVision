package requirements

import (
	"slices"
	"strings"
)

// piece of a pattern for paths: a text, or characters of which fits says whether they belong to it.
type piece struct {
	text string
	fits func(byte) bool
}

var (
	inFolder = piece{fits: func(one byte) bool { return one != '/' }}
	anywhere = piece{fits: func(one byte) bool { return one != '\n' }}
)

// mask chooses documents, as StrictDoc reads include_doc_paths and exclude_doc_paths.
type mask [][]piece // one of them has to fit

func newMask(text string) mask {
	var pieces []piece
	for rest := strings.TrimLeft(text, "/"); rest != ""; {
		if after, ok := strings.CutPrefix(rest, "**"); ok {
			pieces, rest = append(pieces, anywhere), after
		} else if after, ok := strings.CutPrefix(rest, "*"); ok {
			pieces, rest = append(pieces, inFolder), after
		} else {
			end := strings.IndexByte(rest, '*')
			if end < 0 {
				end = len(rest)
			}
			pieces, rest = append(pieces, piece{text: rest[:end]}), rest[end:]
		}
	}
	found := mask{pieces}
	if strings.HasSuffix(text, "/") {
		found[0] = append(found[0], anywhere)
	} else if !strings.HasSuffix(text, "*") {
		found = append(found, append(slices.Clone(pieces), piece{text: "/"}, anywhere))
	}
	if !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "**") {
		for _, one := range found {
			found = append(found, append([]piece{anywhere, {text: "/"}}, one...))
		}
	}
	return found
}

func (m mask) matches(path string) bool {
	return slices.ContainsFunc(m, func(pieces []piece) bool { return covers(pieces, path) })
}

// covers says whether the pieces make up the whole path. It looks at every place once for every piece, so no pattern takes long.
func covers(pieces []piece, path string) bool {
	reached := make([]bool, len(path)+1) // the places up to which the pieces until now can go
	reached[0] = true
	for _, one := range pieces {
		next := make([]bool, len(path)+1)
		for place := range next {
			if one.fits != nil {
				next[place] = reached[place] || place > 0 && next[place-1] && one.fits(path[place-1])
			} else if from := place - len(one.text); from >= 0 {
				next[place] = reached[from] && path[from:place] == one.text
			}
		}
		reached = next
	}
	return reached[len(path)]
}

// glob is a pattern for the names of requirements, such as SYS-*.
type glob []func(rune) bool // nil: any characters

func newGlob(pattern string) glob {
	var found glob
	text := []rune(pattern)
	for i := 0; i < len(text); i++ {
		switch one := text[i]; one {
		case '*':
			if len(found) == 0 || found[len(found)-1] != nil {
				found = append(found, nil)
			}
		case '?':
			found = append(found, func(rune) bool { return true })
		case '[':
			end := i + 1
			if end < len(text) && text[end] == '!' {
				end++
			}
			if end < len(text) && text[end] == ']' {
				end++
			}
			for end < len(text) && text[end] != ']' {
				end++
			}
			if end < len(text) {
				found = append(found, oneOf(text[i+1:end]))
				i = end
				continue
			}
			fallthrough
		default:
			found = append(found, func(r rune) bool { return r == one })
		}
	}
	return found
}

// oneOf the characters or ranges between two square brackets. A range with the wrong order is empty.
func oneOf(text []rune) func(rune) bool {
	type span struct{ from, to rune }
	// Every hyphen between two characters makes a range of them.
	var chunks [][]rune
	start, next := 0, 1
	if text[0] == '!' {
		next = 2
	}
	for next < len(text) {
		at := slices.Index(text[next:], '-')
		if at < 0 {
			break
		}
		chunks = append(chunks, slices.Clone(text[start:next+at]))
		start = next + at + 1
		next = start + 2
	}
	if start < len(text) {
		chunks = append(chunks, slices.Clone(text[start:]))
	} else {
		chunks[len(chunks)-1] = append(chunks[len(chunks)-1], '-')
	}
	for k := len(chunks) - 1; k > 0; k-- {
		if before := chunks[k-1]; before[len(before)-1] > chunks[k][0] {
			chunks[k-1] = append(before[:len(before)-1], chunks[k][1:]...)
			chunks = slices.Delete(chunks, k, k+1)
		}
	}
	type sign struct {
		one   rune
		joins bool // a hyphen that makes a range
	}
	var signs []sign
	for k, chunk := range chunks {
		if k > 0 {
			signs = append(signs, sign{'-', true})
		}
		for _, one := range chunk {
			signs = append(signs, sign{one, false})
		}
	}
	negated := len(signs) > 0 && signs[0].one == '!'
	if negated {
		signs = signs[1:]
	}
	var spans []span
	for i := 0; i < len(signs); i++ {
		one := span{signs[i].one, signs[i].one}
		if i+2 < len(signs) && signs[i+1].joins {
			i += 2
			one.to = signs[i].one
		}
		spans = append(spans, one)
	}
	return func(r rune) bool {
		return slices.ContainsFunc(spans, func(one span) bool { return one.from <= r && r <= one.to }) != negated
	}
}

func (g glob) matches(name string) bool {
	text := []rune(name)
	at, piece, star, from := 0, 0, -1, 0
	for at < len(text) {
		switch {
		case piece < len(g) && g[piece] == nil:
			star, from = piece, at
			piece++
		case piece < len(g) && g[piece](text[at]):
			at++
			piece++
		case star >= 0: // the last star takes one more
			from++
			at, piece = from, star+1
		default:
			return false
		}
	}
	for piece < len(g) && g[piece] == nil {
		piece++
	}
	return piece == len(g)
}
