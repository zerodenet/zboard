package handler

import (
	"errors"
	"net/http"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func (h *handlers) ResetNodeTrafficHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	usage, err := h.services.NodeTraffic.Reset(r.Context(), claims.UserID, nodeID)
	switch {
	case err == nil:
		OK(w, usage)
	case errors.Is(err, network.ErrInventoryNotFound):
		NotFound(w)
	case errors.Is(err, network.ErrProviderPermission):
		Forbidden(w, "管理员权限已失效。")
	case errors.Is(err, network.ErrNodeTrafficNotSampled):
		BadRequest(w, err.Error())
	default:
		ServerError(w, err)
	}
}
