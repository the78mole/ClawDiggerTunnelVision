// Package life knows from the signs of life in the database whether the service works.
package life

import (
	"context"
	"time"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// Poll is the name of the sign after every regular look at the platform.
const Poll = "poll"

// silence is after how long without a sign the service counts as stuck.
const silence = 15 * time.Minute

// IsAlive says whether the service has looked at the platform not long ago, and when it did. Zero: never.
func IsAlive(ctx context.Context, s *store.Store, pollSeconds int, now time.Time) (last time.Time, alive bool, err error) {
	last, err = s.LastSign(ctx, Poll)
	return last, !last.IsZero() && now.Sub(last) <= silence+time.Duration(pollSeconds)*time.Second, err
}
