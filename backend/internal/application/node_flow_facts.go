package application

import (
	"context"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/flowstore"
)

func (s *Services) NodeFlowFacts(ctx context.Context, nodeID uint, canViewIdentity bool, keys []flowstore.Key) flowstore.Facts {
	return flowstore.Load(ctx, s.Identity.db, nodeID, canViewIdentity, keys)
}
