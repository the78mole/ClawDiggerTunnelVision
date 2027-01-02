// Package control says what the service may do in a repository.
package control

import "errors"

// Access to a repository.
type Access int

const (
	None   Access = iota
	Ending        // deactivated a short time ago: what has begun is finished
	Full
)

var words = map[Access]string{None: "none", Ending: "ending", Full: "full"}

// MarshalText gives the word for it.
func (a Access) MarshalText() ([]byte, error) {
	if word, known := words[a]; known {
		return []byte(word), nil
	}
	return nil, errors.New("no access of this kind")
}

// UnmarshalText reads one of these words. Another one is an error, and then there is no access.
func (a *Access) UnmarshalText(text []byte) error {
	*a = None
	for access, word := range words {
		if word == string(text) {
			*a = access
			return nil
		}
	}
	return errors.New("no access of this kind")
}
