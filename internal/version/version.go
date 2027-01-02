// Package version knows from which release this program is.
package version

// Number is set by the build: -ldflags "-X .../internal/version.Number=1.2.3".
var Number = Own

// Own is the number of a build that did not come from the release workflow.
const Own = "0.0.0"
