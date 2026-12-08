package network

import (
	"context"
	"errors"
)

var (
	ErrNodeGroupRemovalUnavailable = errors.New("node group removal capability unavailable")
	ErrNodeGroupRemovalPermission  = errors.New("node group removal requires current administrator")
)

type NodeGroupRemovalFacts struct {
	ID             uint `json:"id"`
	AlreadyDeleted bool `json:"already_deleted,omitempty"`
}

type NodeGroupRemovalRepository interface {
	CheckNodeGroupDeletion(context.Context, uint, uint) (DeletionCheck, error)
	RemoveNodeGroup(context.Context, uint, uint) (NodeGroupRemovalFacts, error)
}

type NodeGroupRemoval struct {
	Repository NodeGroupRemovalRepository
}

func (s NodeGroupRemoval) Check(ctx context.Context, actor, id uint) (DeletionCheck, error) {
	if s.Repository == nil || actor == 0 {
		return DeletionCheck{}, ErrNodeGroupRemovalUnavailable
	}
	if id == 0 {
		return DeletionCheck{}, ErrNodeGroupNotFound
	}
	return s.Repository.CheckNodeGroupDeletion(ctx, actor, id)
}

func (s NodeGroupRemoval) Remove(ctx context.Context, actor, id uint) (NodeGroupRemovalFacts, error) {
	if s.Repository == nil || actor == 0 {
		return NodeGroupRemovalFacts{}, ErrNodeGroupRemovalUnavailable
	}
	if id == 0 {
		return NodeGroupRemovalFacts{}, ErrNodeGroupNotFound
	}
	return s.Repository.RemoveNodeGroup(ctx, actor, id)
}
