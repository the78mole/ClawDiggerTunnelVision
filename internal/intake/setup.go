package intake

import (
	"context"
	"log/slog"
	"reflect"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/github"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/starter"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// setupAge is how long what is known of a settings file counts.
const setupAge = 10 * time.Minute

// setUp looks for the settings file. If there is none, it opens a pull request for it, once. It only does so where a person
// has activated the repository with writing into it. Otherwise the web page has a link.
//
// @relation(REV-087, REV-105, scope=function)
func (i *Intake) setUp(ctx context.Context, name string) error {
	id, err := i.identify(ctx, name, 0)
	if err != nil {
		return err
	}
	before, err := i.store.Setup(ctx, id)
	if err != nil {
		return err
	}
	found, err := i.findSetup(ctx, name)
	if err != nil {
		return err
	}
	if found == nil {
		if before != nil && (before.Pull != "" || before.Removed) {
			return nil
		}
		if found, err = i.propose(ctx, name, id, before != nil && before.Exists); err != nil {
			return err
		}
	}
	if before != nil && reflect.DeepEqual(*before, *found) {
		return nil
	}
	log := slog.With("repository", name)
	if found.Overruled != "" {
		log.Warn("a second settings file has no effect", "file", found.Overruled, "counts", found.File)
	}
	for _, one := range found.Unknown {
		log.Warn("a setting is left out, because this version does not know it", "file", found.File, "setting", one)
	}
	if found.Refused != "" {
		log.Warn("no pull request for the settings file", "reason", found.Refused)
	}
	return i.store.KeepSetup(ctx, id, *found)
}

// findSetup gives what the repository has, or nil if it has no settings file.
func (i *Intake) findSetup(ctx context.Context, name string) (*store.Setup, error) {
	var found *store.Setup
	for _, path := range config.Files {
		content, exists, err := i.platform.File(ctx, name, path)
		switch {
		case err != nil:
			return nil, err
		case exists && found != nil:
			found.Overruled = path
		case exists:
			found = &store.Setup{Exists: true, File: path}
			if settings, err := i.settings.ForRepository(path, content); err == nil && len(settings.Unknown) > 0 { // a broken file is for the next review to report
				found.Unknown = settings.Unknown
			}
		}
	}
	return found, nil
}

func (i *Intake) propose(ctx context.Context, name string, id int64, removed bool) (*store.Setup, error) {
	if removed {
		return &store.Setup{Removed: true}, nil
	}
	if publishes, err := i.repositories.Publishes(ctx, name); err != nil {
		return nil, err
	} else if !publishes || i.repositories.IsFixed(name) {
		return &store.Setup{}, nil
	}
	if err := i.verify(ctx, name, id); err != nil {
		return nil, err
	}
	address, err := i.platform.ProposeFile(ctx, name, config.Files[0], starter.Text, starter.Branch, starter.Title, starter.Body())
	if github.IsLasting(err) {
		return &store.Setup{Refused: err.Error()}, nil
	} else if err != nil { // the next look tries again
		return nil, err
	}
	slog.Info("a settings file is proposed", "repository", name, "address", address)
	return &store.Setup{Pull: address}, nil
}
