// Package starter has the first settings file of a repository, and the pull request that proposes it.
//
// @relation(REV-087, REV-090, scope=file)
package starter

import (
	_ "embed" // for the file below

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
)

// Branch is never used for anything else, so it also shows whether there was such a pull request before.
const Branch = "clawdigger/settings"

// Title of the pull request.
const Title = "chore: add settings for ClawDigger"

// Text has all settings with their defaults.
//
//go:embed clawdigger_default.yml
var Text string

// Body of the pull request.
func Body() string {
	file := config.Files[0]
	return "This repository was activated in ClawDigger and has no `" + file + "` yet. This pull request adds one.\n\n" +
		"It contains the settings with the defaults of ClawDigger. Change or extend what you need, here or later. " +
		"Where your installation has other values under `review`, those in this file win: delete the lines that you " +
		"do not want to set here. If you close this pull request, ClawDigger goes on with the settings of the " +
		"installation and does not open another one.\n\n" +
		"[What the settings mean](https://github.com/the78mole/ClawDiggerTunnelVision/blob/main/docs/installation.md#settings-in-a-repository)\n"
}
