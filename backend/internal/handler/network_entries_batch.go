package handler

import (
	"errors"
	"net/http"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func (h *handlers) NetworkEntryBatchCreateHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	var request network.NetworkEntryBatchRequest
	if err := decodeBody(r, &request); err != nil {
		BadRequest(w, err.Error())
		return
	}
	service := h.services.NetworkEntryMutations(h.credentialCipher, proxyPoolMutationInspector{h: h})
	results, err := service.CreateBatch(r.Context(), claims.UserID, request)
	if err != nil {
		var validation *network.NetworkEntryMutationValidation
		switch {
		case errors.As(err, &validation):
			BadRequestFields(w, "批量转发未保存。", map[string]string{"configuration": err.Error()})
		case errors.Is(err, network.ErrNetworkEntryPermission):
			Forbidden(w, "管理员权限已失效。")
		default:
			ServerError(w, err)
		}
		return
	}
	entries := make([]networkEntryView, 0, len(results))
	for _, result := range results {
		entries = append(entries, networkEntryView{NetworkEntryRecord: result.Entry, Pending: true})
	}
	OK(w, entries)
}
