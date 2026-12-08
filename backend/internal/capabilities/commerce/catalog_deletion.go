package commerce

import (
	"context"
	"errors"
)

var ErrCatalogEntryInUse = errors.New("catalog entry is referenced")

type CatalogDeletionBlocker struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Href    string `json:"href,omitempty"`
}

type CatalogDeletionCheck struct {
	ID             uint                     `json:"id"`
	Name           string                   `json:"name"`
	AlreadyDeleted bool                     `json:"already_deleted"`
	Blockers       []CatalogDeletionBlocker `json:"blockers"`
	Warnings       []CatalogDeletionBlocker `json:"warnings"`
	Effects        []string                 `json:"effects"`
}

type CatalogDeletionBlocked struct {
	Check CatalogDeletionCheck
}

func (e *CatalogDeletionBlocked) Error() string {
	return "删除前置校验未通过，请先处理列出的依赖。"
}

func (e *CatalogDeletionBlocked) Unwrap() error {
	return ErrCatalogEntryInUse
}

type CatalogDeletionRepository interface {
	DeletePlan(context.Context, uint, uint) error
	DeleteSKU(context.Context, uint, uint) error
}

type CatalogDeletionCheckRepository interface {
	CheckPlanDeletion(context.Context, uint, uint) (CatalogDeletionCheck, error)
	CheckSKUDeletion(context.Context, uint, uint) (CatalogDeletionCheck, error)
}

type CatalogDeletion struct{ Repository CatalogDeletionRepository }

func (s CatalogDeletion) CheckPlan(ctx context.Context, actor, id uint) (CatalogDeletionCheck, error) {
	if actor == 0 {
		return CatalogDeletionCheck{}, ErrPermission
	}
	if id == 0 {
		return CatalogDeletionCheck{}, ErrNotFound
	}
	checker, ok := s.Repository.(CatalogDeletionCheckRepository)
	if !ok {
		return CatalogDeletionCheck{}, errors.New("catalog deletion check unavailable")
	}
	return checker.CheckPlanDeletion(ctx, actor, id)
}

func (s CatalogDeletion) CheckSKU(ctx context.Context, actor, id uint) (CatalogDeletionCheck, error) {
	if actor == 0 {
		return CatalogDeletionCheck{}, ErrPermission
	}
	if id == 0 {
		return CatalogDeletionCheck{}, ErrNotFound
	}
	checker, ok := s.Repository.(CatalogDeletionCheckRepository)
	if !ok {
		return CatalogDeletionCheck{}, errors.New("catalog deletion check unavailable")
	}
	return checker.CheckSKUDeletion(ctx, actor, id)
}

func (s CatalogDeletion) DeletePlan(ctx context.Context, actor, id uint) error {
	if actor == 0 {
		return ErrPermission
	}
	if id == 0 {
		return ErrNotFound
	}
	return s.Repository.DeletePlan(ctx, actor, id)
}

func (s CatalogDeletion) DeleteSKU(ctx context.Context, actor, id uint) error {
	if actor == 0 {
		return ErrPermission
	}
	if id == 0 {
		return ErrNotFound
	}
	return s.Repository.DeleteSKU(ctx, actor, id)
}
