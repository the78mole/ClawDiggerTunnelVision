// Package rights decides in one place who may do what: in which repositories the service works, which accounts it listens to,
// and what an access token can ask for. All of it is in the database, which only the coordinator can change.
package rights

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/control"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// Repositories are those of the settings, and those that a person has activated.
//
// @relation(REV-086, scope=class)
type Repositories struct {
	store    *store.Store
	platform string
	fixed    []string
	publish  []string
}

// NewRepositories for the settings of this installation.
func NewRepositories(settings config.Settings, s *store.Store) Repositories {
	return Repositories{store: s, platform: settings.URL, fixed: settings.Repositories, publish: settings.Publish}
}

// IsFixed says whether the settings contain it. Then a person can only pause it.
func (r Repositories) IsFixed(name string) bool {
	return slices.ContainsFunc(r.fixed, func(fixed string) bool { return strings.EqualFold(fixed, name) })
}

// Active are the repositories in which the service works.
func (r Repositories) Active(ctx context.Context) ([]string, error) {
	found := slices.Clone(r.fixed)
	known, err := r.store.AllKnown(ctx, r.platform)
	for _, one := range known {
		if one.IsActive() && !r.IsFixed(one.Name) {
			found = append(found, one.Name)
		}
	}
	return found, err
}

// IsActive says whether the service works in this repository.
func (r Repositories) IsActive(ctx context.Context, name string) (bool, error) {
	if r.IsFixed(name) {
		return true, nil
	}
	known, err := r.known(ctx, name)
	return known.IsActive(), err
}

// Publishes says whether the service writes into this repository. The settings decide for those that they contain.
func (r Repositories) Publishes(ctx context.Context, name string) (bool, error) {
	if r.IsFixed(name) {
		return slices.Contains(r.publish, name), nil
	}
	known, err := r.known(ctx, name)
	return known.IsActive() && known.Choice == store.Publish, err
}

// PausedSince says whether a repository is paused, and from when on.
//
// @relation(REV-049, scope=function)
func (r Repositories) PausedSince(ctx context.Context, name string) (since time.Time, paused bool, err error) {
	known, err := r.known(ctx, name)
	return known.Paused, !known.Paused.IsZero(), err
}

// Access says what is possible for a repository. After it was deactivated, what has begun is finished, however long that
// takes, such as a batch.
func (r Repositories) Access(ctx context.Context, name string) (control.Access, error) {
	active, err := r.IsActive(ctx, name)
	if err != nil {
		return control.None, err
	}
	if active {
		return control.Full, nil
	}
	known, err := r.known(ctx, name)
	if err != nil || known.Ended.IsZero() {
		return control.None, err
	}
	if busy, err := r.store.IsBusy(ctx, known.ID); !busy || err != nil {
		return control.None, err
	}
	return control.Ending, nil
}

// Ending are those that somebody has deactivated, and where something that has begun is not finished. What a person
// has chosen since then does not matter: entries among the checks can still be open from before.
func (r Repositories) Ending(ctx context.Context) (found []store.Known, err error) {
	all, err := r.store.AllKnown(ctx, r.platform)
	if err != nil {
		return nil, err
	}
	for _, one := range all {
		if one.Ended.IsZero() || r.IsFixed(one.Name) {
			continue
		}
		if busy, err := r.store.IsBusy(ctx, one.ID); err != nil {
			return nil, err
		} else if busy {
			found = append(found, one)
		}
	}
	return found, nil
}

// known is empty for a repository that nobody has seen.
func (r Repositories) known(ctx context.Context, name string) (store.Known, error) {
	found, err := r.store.Known(ctx, r.platform, name)
	if errors.Is(err, store.ErrUnknown) {
		return store.Known{}, nil
	}
	return found, err
}
