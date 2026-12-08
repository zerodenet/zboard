package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/zerodenet/zboard/backend/internal/capabilities/commerce"
)

func (h *handlers) PlanDeletionCheckHandler(w http.ResponseWriter, r *http.Request) {
	h.checkCatalogDeletion(w, r, true)
}

func (h *handlers) PlanSKUDeletionCheckHandler(w http.ResponseWriter, r *http.Request) {
	h.checkCatalogDeletion(w, r, false)
}

func (h *handlers) checkCatalogDeletion(w http.ResponseWriter, r *http.Request, plan bool) {
	actor, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	prefix := "/api/v1/admin/plan-skus/"
	if plan {
		prefix = "/api/v1/admin/plans/"
	}
	id, err := parsePathID(strings.TrimSuffix(r.URL.Path, "/deletion-check"), prefix)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	var check commerce.CatalogDeletionCheck
	if plan {
		check, err = h.services.CatalogDeletion.CheckPlan(r.Context(), actor.UserID, id)
	} else {
		check, err = h.services.CatalogDeletion.CheckSKU(r.Context(), actor.UserID, id)
	}
	switch {
	case errors.Is(err, commerce.ErrPermission):
		Forbidden(w, "需要当前有效的管理员权限。")
	case errors.Is(err, commerce.ErrNotFound):
		NotFound(w)
	case err != nil:
		writeCommercePersistenceFailure(w, "无法检查删除依赖，请稍后重试。")
	default:
		OK(w, check)
	}
}

func (h *handlers) PlanDeleteCommerceHandler(w http.ResponseWriter, r *http.Request) {
	h.deleteCatalogEntry(w, r, true)
}
func (h *handlers) PlanSKUDeleteCommerceHandler(w http.ResponseWriter, r *http.Request) {
	h.deleteCatalogEntry(w, r, false)
}
func (h *handlers) deleteCatalogEntry(w http.ResponseWriter, r *http.Request, plan bool) {
	actor, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	prefix := "/api/v1/admin/plan-skus/"
	if plan {
		prefix = "/api/v1/admin/plans/"
	}
	id, err := parsePathID(r.URL.Path, prefix)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	if plan {
		err = h.services.CatalogDeletion.DeletePlan(r.Context(), actor.UserID, id)
	} else {
		err = h.services.CatalogDeletion.DeleteSKU(r.Context(), actor.UserID, id)
	}
	var blocked *commerce.CatalogDeletionBlocked
	switch {
	case errors.Is(err, commerce.ErrPermission):
		Forbidden(w, "需要当前有效的管理员权限。")
	case errors.Is(err, commerce.ErrNotFound):
		NotFound(w)
	case errors.As(err, &blocked):
		writeJSON(w, http.StatusConflict, blocked.Error(), blocked.Check)
	case errors.Is(err, commerce.ErrCatalogEntryInUse):
		writeJSON(w, http.StatusConflict, "仍有待履约订单、有效订阅或自动续费引用，无法删除。可将套餐转为草稿或停用销售规格。", nil)
	case err != nil:
		writeCommercePersistenceFailure(w, "删除失败，请稍后重试。")
	default:
		OK(w, map[string]any{"id": id})
	}
}
