package handler

import (
	"errors"
	"net/http"
	"strings"

	networkcap "github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func (h *handlers) NodeGroupDeletionCheckHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	id, err := parsePathID(strings.TrimSuffix(r.URL.Path, "/deletion-check"), "/api/v1/admin/node-groups/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	check, err := h.services.NodeGroupRemoval.Check(r.Context(), claims.UserID, id)
	if err != nil {
		writeNodeGroupRemovalError(w, err)
		return
	}
	OK(w, check)
}

func (h *handlers) NodeGroupDeleteHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	id, err := parsePathID(r.URL.Path, "/api/v1/admin/node-groups/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	facts, err := h.services.NodeGroupRemoval.Remove(r.Context(), claims.UserID, id)
	if err != nil {
		writeNodeGroupRemovalError(w, err)
		return
	}
	h.StartNodePublishWorker()
	OK(w, facts)
}

func writeNodeGroupRemovalError(w http.ResponseWriter, err error) {
	if writeResourceBusy(w, err) {
		return
	}
	var blocked *networkcap.DeletionBlocked
	switch {
	case errors.As(err, &blocked):
		writeJSON(w, http.StatusConflict, blocked.Error(), blocked.Check)
	case errors.Is(err, networkcap.ErrNodeGroupNotFound):
		NotFound(w)
	case errors.Is(err, networkcap.ErrNodeGroupRemovalPermission):
		Forbidden(w, "管理员权限已失效。")
	default:
		ServerError(w, err)
	}
}
