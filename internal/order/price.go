package order

import (
	"context"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/model"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/money"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/store"
)

// PartPrice says what a part with so many lines costs without batches, by the experience with this model.
func PartPrice(ctx context.Context, from *store.Store, name string) (func(lines int) (money.Money, error), error) {
	sizes, err := from.PartSizes(ctx, name)
	if err != nil {
		return nil, err
	}
	earlier := make([]model.Done, len(sizes))
	for i, one := range sizes {
		earlier[i] = model.Done(one)
	}
	return func(lines int) (money.Money, error) { return model.EstimatePart(name, lines, earlier) }, nil
}
