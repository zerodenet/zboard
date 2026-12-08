package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

func (h *handlers) PortForwardsHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	portForwards := h.services.PortForwards()
	switch r.Method {
	case http.MethodGet:
		now := time.Now().UTC()
		var from time.Time
		switch r.URL.Query().Get("period") {
		case "", "month":
			from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		case "today":
			from = now.Truncate(24 * time.Hour)
		case "all":
			from = time.Unix(0, 0)
		default:
			BadRequest(w, "无效的流量统计周期。")
			return
		}
		rows, err := portForwards.List(r.Context(), claims.UserID, from.Unix(), now.Truncate(time.Hour).Add(time.Hour).Unix())
		if err != nil {
			writePortForwardError(w, err)
			return
		}
		OK(w, rows)
	case http.MethodPost:
		var batch network.PortForwardBatch
		if err := decodeBody(r, &batch); err != nil {
			BadRequest(w, err.Error())
			return
		}
		rows, err := portForwards.Create(r.Context(), claims.UserID, batch)
		if err != nil {
			writePortForwardError(w, err)
			return
		}
		OK(w, rows)
	case http.MethodPatch, http.MethodPut, http.MethodDelete:
		id, err := parsePathID(r.URL.Path, "/api/v1/admin/port-forwards/")
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		if r.Method == http.MethodPatch {
			var update network.PortForwardUpdate
			if err := decodeBody(r, &update); err != nil {
				BadRequest(w, err.Error())
				return
			}
			if err := portForwards.Update(r.Context(), claims.UserID, id, update); err != nil {
				writePortForwardError(w, err)
				return
			}
			OK(w, map[string]uint{"id": id})
			return
		}
		var request struct {
			Enabled *bool `json:"enabled"`
		}
		if r.Method == http.MethodPut {
			if err := decodeBody(r, &request); err != nil || request.Enabled == nil {
				BadRequest(w, "请指定启用状态。")
				return
			}
		}
		if err := portForwards.Change(r.Context(), claims.UserID, id, request.Enabled); err != nil {
			writePortForwardError(w, err)
			return
		}
		OK(w, map[string]uint{"id": id})
	}
}

func writePortForwardError(w http.ResponseWriter, err error) {
	var validation *network.NetworkEntryMutationValidation
	switch {
	case errors.As(err, &validation):
		BadRequest(w, validation.Error())
	case errors.Is(err, network.ErrPortForwardMissing):
		NotFound(w)
	default:
		if !writeNodeAdministrationError(w, err) {
			ServerError(w, err)
		}
	}
}

func portForwardSample(nodeID uint, event zeroEventEnvelope, flow zeroFlowProjection) (network.PortForwardSample, bool) {
	kind := network.TunnelKindPortForward
	id, ok := network.ParsePortForwardTag(flow.InboundTag)
	if !ok {
		id, ok = network.ParseNetworkEntryTag(flow.InboundTag)
		if !ok {
			return network.PortForwardSample{}, false
		}
		kind = network.TunnelKindNetworkEntry
	}
	core := strings.TrimSpace(event.CoreInstanceID)
	if core == "" {
		core = strings.TrimSpace(event.SourceID)
	}
	return network.PortForwardSample{
		Kind: kind, NodeID: nodeID, ForwardID: id, CoreID: core, FlowID: flow.FlowID,
		BytesUp: flow.BytesUp, BytesDown: flow.BytesDown, At: zeroEventTime(event, time.Now().UTC()),
	}, true
}

func (h *handlers) writePortForwardTrafficReceipt(w http.ResponseWriter, r *http.Request, nodeID uint, event zeroEventEnvelope, flow zeroFlowProjection) bool {
	sample, ok := portForwardSample(nodeID, event, flow)
	if !ok {
		return false
	}
	if err := h.services.PortForwards().RecordTraffic(r.Context(), []network.PortForwardSample{sample}); err != nil {
		ServerError(w, err)
		return true
	}
	OK(w, map[string]interface{}{"accepted": true, "event_id": event.EventID})
	return true
}

func zeroPortForwardTrafficCounter(payload, traffic map[string]interface{}, key string, fallback int64) int64 {
	if value, ok := int64Value(traffic[key]); ok && value >= 0 {
		return value
	}
	if value, ok := int64Value(payload[key]); ok && value >= 0 {
		return value
	}
	return fallback
}
