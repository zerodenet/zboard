package handler

import (
	"context"

	sshadapter "github.com/zerodenet/zboard/backend/internal/adapters/ssh"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
)

type zeroKernelRemoteDialer struct {
	h    *handlers
	node model.Node
}

func (d zeroKernelRemoteDialer) Dial(ctx context.Context) (zeroadapter.KernelRemoteSession, error) {
	if lease := sharedNodeSSHFromContext(ctx, d.node.ID); lease != nil {
		return lease.borrow(ctx, d.node, func(dialCtx context.Context) (*sshadapter.RemoteSession, error) {
			client, _, err := d.h.dialNodeSSHContext(dialCtx, d.node)
			if err != nil {
				return nil, err
			}
			return d.h.newSSHRemoteSession(client, d.node), nil
		})
	}
	client, _, err := d.h.dialNodeSSHContext(ctx, d.node)
	if err != nil {
		return nil, err
	}
	return d.h.newSSHRemoteSession(client, d.node), nil
}
