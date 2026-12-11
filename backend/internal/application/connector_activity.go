package application

import (
	"context"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/networkstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func (s *Services) ConnectorActivityObserver() network.ConnectorActivityObserver {
	return network.ConnectorActivityObserver{Repository: networkstore.ConnectorActivity{DB: s.Identity.db}}
}

func (s *Services) TouchControlLink(ctx context.Context, nodeID uint, at time.Time, kernelVersion string) error {
	return networkstore.ConnectorActivity{DB: s.Identity.db}.TouchControlLink(ctx, nodeID, at, kernelVersion)
}

func (s *Services) HasPendingNodePublication(ctx context.Context, nodeID uint) (bool, error) {
	return networkstore.ConnectorActivity{DB: s.Identity.db}.HasPendingNodePublication(ctx, nodeID)
}
