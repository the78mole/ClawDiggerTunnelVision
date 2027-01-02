// Package secret reads keys from files.
package secret

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const maxFile = 64 << 10

// Read gives the content of the file without white space around it. An empty file is an error.
func Read(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxFile {
		return "", fmt.Errorf("%s is too large for a key", path)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return "", errors.New(path + " is empty")
	}
	return text, nil
}
