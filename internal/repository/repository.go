// Package repository checks names of repositories.
package repository

import (
	"regexp"
	"strings"
)

var (
	valid = regexp.MustCompile(`^[A-Za-z0-9-]{1,100}/[A-Za-z0-9._-]{1,100}$`)
	dots  = regexp.MustCompile(`/\.{1,2}$`)
)

// Valid says whether name is a full name such as owner/name. What it accepts needs no escaping in the path of
// an address, and "." and ".." cannot lead to another one.
func Valid(name string) bool {
	return valid.MatchString(name) && !dots.MatchString(name)
}

// FileName is the name of a file for a repository. GitHub ignores upper and lower case in names, so this does too.
func FileName(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), "/", "%2F")
}
