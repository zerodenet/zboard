package network

import "context"

type ProxyPoolBindingRepository interface {
	SetProxyPoolNodeReference(context.Context, uint, uint, uint, bool) error
}

type ProxyPoolDeletionCheckRepository interface {
	CheckProxyPoolDeletion(context.Context, uint, uint) (DeletionCheck, error)
}

func (s ProxyPoolMutations) SetNodeReference(ctx context.Context, actor, pool, node uint, attach bool) error {
	repository, ok := s.Repository.(ProxyPoolBindingRepository)
	if !ok || actor == 0 || pool == 0 || node == 0 {
		return ErrProxyPoolMutationUnavailable
	}
	return repository.SetProxyPoolNodeReference(ctx, actor, pool, node, attach)
}

func (s ProxyPoolMutations) CheckDeletion(ctx context.Context, actor, pool uint) (DeletionCheck, error) {
	repository, ok := s.Repository.(ProxyPoolDeletionCheckRepository)
	if !ok || actor == 0 {
		return DeletionCheck{}, ErrProxyPoolMutationUnavailable
	}
	if pool == 0 {
		return DeletionCheck{}, ErrProxyPoolNotFound
	}
	return repository.CheckProxyPoolDeletion(ctx, actor, pool)
}
