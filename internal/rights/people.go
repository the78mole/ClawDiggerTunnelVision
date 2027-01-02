package rights

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// People compares accounts with the lists of the settings. On the platform, somebody else can take a name after its owner has
// changed it. The number never changes, so a name belongs to the account that first used it here.
//
// @relation(REV-058, REV-125, scope=class)
type People struct{ Store *store.Store }

// IsListed says whether the list contains this account. Another account that has taken over a name does not count, and neither
// does one whose number cannot be kept.
func (p People) IsListed(ctx context.Context, listed []config.Account, number int64, login string) bool {
	return p.isListed(ctx, listed, number, login, p.Store.FirstAccount)
}

// IsStillListed is the same for an account that was let in before. It only reads, so that an old account cannot take a name
// back that was given free for somebody else.
func (p People) IsStillListed(ctx context.Context, listed []config.Account, number int64, login string) bool {
	return p.isListed(ctx, listed, number, login, func(ctx context.Context, name string, _ int64) (int64, error) { return p.Store.Account(ctx, name) })
}

func (p People) isListed(ctx context.Context, listed []config.Account, number int64, login string,
	kept func(ctx context.Context, name string, number int64) (int64, error)) bool {
	name := strings.ToLower(login)
	if number <= 0 {
		return false
	}
	if slices.Contains(listed, config.Account{Number: number}) {
		return true
	}
	if name == "" || !slices.Contains(listed, config.Account{Name: name}) {
		return false
	}
	known, err := kept(ctx, name, number)
	if err != nil {
		slog.Error("not let in: it is not known whose name this is", "account", name, "number", number, "error", err)
		return false
	}
	if known != number && known != 0 {
		slog.Warn("not let in: this name belonged to another account before. If that is right, write the number into the settings",
			"account", name, "before", known, "now", number)
	}
	return known == number
}

// IsBlocked says whether the list contains this account, or its name, or a name it had here when that was listed. So a block
// also holds for an earlier owner of the name. If that cannot be read, the account counts as blocked.
func (p People) IsBlocked(ctx context.Context, listed []config.Account, number int64, login string) bool {
	name := strings.ToLower(login)
	if number > 0 && slices.Contains(listed, config.Account{Number: number}) {
		return true
	}
	if name != "" && slices.Contains(listed, config.Account{Name: name}) {
		if err := p.Store.Block(ctx, name, number); err != nil {
			slog.Warn("this account would not stay blocked under a new name", "account", name, "error", err)
		}
		return true
	}
	if number <= 0 {
		return false
	}
	for _, other := range listed {
		if other.Name == "" {
			continue
		}
		before, err := p.Store.WasBlocked(ctx, other.Name, number)
		if err != nil {
			slog.Error("it is not known whether this account is blocked, so it is", "account", name, "error", err)
		}
		if before || err != nil {
			return true
		}
	}
	return false
}
