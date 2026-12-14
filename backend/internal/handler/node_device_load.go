package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

const (
	deviceLoadRetention     = 7 * 24 * time.Hour
	deviceLoadSampleSeconds = 30
	deviceLoadMinuteMS      = int64(time.Minute / time.Millisecond)
)

type deviceLoadCapacity struct {
	Used      uint64 `json:"used_bytes"`
	Total     uint64 `json:"total_bytes"`
	Available uint64 `json:"available_bytes"`
}

type deviceLoadInterface struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	RX          *float64 `json:"rx_bytes_per_second"`
	TX          *float64 `json:"tx_bytes_per_second"`
}

type deviceLoadSample struct {
	Core    string                `json:"core_instance_id,omitempty"`
	At      int64                 `json:"sampled_at_unix_ms"`
	CPU     *float64              `json:"cpu_percent"`
	Memory  *deviceLoadCapacity   `json:"memory"`
	Disk    *deviceLoadCapacity   `json:"filesystem"`
	Network []deviceLoadInterface `json:"network"`
}

type deviceLoadResponse struct {
	Supported     bool               `json:"supported"`
	Now           time.Time          `json:"now"`
	RangeMinutes  int                `json:"range_minutes"`
	SampleSeconds int                `json:"sample_seconds"`
	Stale         bool               `json:"stale"`
	Current       *deviceLoadSample  `json:"current"`
	Points        []deviceLoadSample `json:"points"`
}

func (h *handlers) deviceLoadForPublication(ctx context.Context, node model.Node, probe kernelProbe) bool {
	store := h.services.NodeDeviceLoad
	if probe.DeviceLoadKnown {
		if err := store.SetCapability(ctx, node, probe.BinarySHA256, probe.DeviceLoad, time.Now().UTC()); err != nil && ctx.Err() == nil {
			log.Printf("record node load capability for node %d: %v", node.ID, err)
		}
		return probe.DeviceLoad
	}
	checked, err := store.Capability(ctx, node.ID, node.AssetTag)
	if err != nil || !checked.Supported {
		return false
	}
	return probe.BinarySHA256 == "" || checked.BinarySHA256 == "" || checked.BinarySHA256 == probe.BinarySHA256
}

func parseDeviceLoadSample(event zeroEventEnvelope) (deviceLoadSample, error) {
	var sample deviceLoadSample
	invalid := errors.New("invalid Zero device load sample")
	if len(event.Payload) > 64<<10 || json.Unmarshal(event.Payload, &sample) != nil ||
		sample.At <= 0 || sample.At != event.OccurredAtUnixMillis ||
		sample.Core == "" || sample.Core != strings.TrimSpace(event.CoreInstanceID) ||
		len(sample.Network) > 128 || !validDeviceLoadValue(sample.CPU, 100) {
		return sample, invalid
	}
	for _, capacity := range []*deviceLoadCapacity{sample.Memory, sample.Disk} {
		if capacity != nil && (capacity.Total == 0 || capacity.Used > capacity.Total || capacity.Available > capacity.Total) {
			return sample, invalid
		}
	}
	names := make(map[string]bool, len(sample.Network))
	for _, iface := range sample.Network {
		if strings.TrimSpace(iface.Name) == "" || len(iface.Name) > 256 || len(iface.DisplayName) > 256 ||
			names[iface.Name] || !validDeviceLoadValue(iface.RX, math.MaxFloat64) || !validDeviceLoadValue(iface.TX, math.MaxFloat64) {
			return sample, invalid
		}
		names[iface.Name] = true
	}
	return sample, nil
}

func validDeviceLoadValue(value *float64, max float64) bool {
	return value == nil || (*value >= 0 && *value <= max)
}

func (h *handlers) recordDeviceLoad(ctx context.Context, node network.EventNode, sample deviceLoadSample, now time.Time) error {
	if sample.At < now.Add(-deviceLoadRetention).UnixMilli() || sample.At > now.Add(time.Minute).UnixMilli() {
		return nil
	}
	sample.Core = ""
	payload, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	row := model.NodeDeviceLoadMinute{NodeID: node.ID, AssetTag: node.AssetTag, Minute: sample.At / deviceLoadMinuteMS, SampledAtMS: sample.At, Payload: payload}
	if err := h.services.NodeDeviceLoad.Record(ctx, row); err != nil {
		return err
	}
	if current, err := h.services.NodeDeviceLoad.Capability(ctx, node.ID, node.AssetTag); err == nil && !current.Supported && current.CheckedAt.IsZero() {
		if setErr := h.services.NodeDeviceLoad.SetCapability(ctx, model.Node{ID: node.ID, AssetTag: node.AssetTag}, "", true, now); setErr != nil && ctx.Err() == nil {
			log.Printf("confirm load capability from telemetry for node %d: %v", node.ID, setErr)
		}
		return nil
	}
	if err := h.services.NodeDeviceLoad.RefreshConfirmedCapability(ctx, node.ID, node.AssetTag, now, now.Add(-6*time.Hour)); err != nil && ctx.Err() == nil {
		log.Printf("refresh confirmed load capability for node %d: %v", node.ID, err)
	}
	return nil
}

func (h *handlers) NodeDeviceLoadHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := h.requireAdmin(w, r); err != nil {
		return
	}
	id, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	rangeMinutes := 360
	switch r.URL.Query().Get("range") {
	case "", "360":
	case "60":
		rangeMinutes = 60
	case "720":
		rangeMinutes = 720
	case "1440":
		rangeMinutes = 1440
	default:
		BadRequest(w, "无效的负载时间范围")
		return
	}
	node, err := h.loadNodeContext(r.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		NotFound(w)
		return
	}
	if err != nil {
		ServerError(w, err)
		return
	}
	result, err := h.readDeviceLoad(r.Context(), node, rangeMinutes, time.Now().UTC())
	if err != nil {
		ServerError(w, err)
		return
	}
	OK(w, result)
}

func (h *handlers) readDeviceLoad(ctx context.Context, node model.Node, minutes int, now time.Time) (deviceLoadResponse, error) {
	result := deviceLoadResponse{Now: now, RangeMinutes: minutes, SampleSeconds: deviceLoadSampleSeconds, Points: []deviceLoadSample{}}
	store := h.services.NodeDeviceLoad
	status, err := store.Capability(ctx, node.ID, node.AssetTag)
	if err != nil || !status.Supported {
		return result, err
	}
	result.Supported = true
	from := now.Add(-time.Duration(minutes)*time.Minute).UnixMilli() / deviceLoadMinuteMS
	rows, err := store.Minutes(ctx, node, from, now.UnixMilli()/deviceLoadMinuteMS, minutes+1)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		if row.SampledAtMS > now.UnixMilli() {
			continue
		}
		var sample deviceLoadSample
		if err := json.Unmarshal(row.Payload, &sample); err != nil {
			return result, err
		}
		result.Points = append(result.Points, sample)
	}
	if count := len(result.Points); count > 0 {
		result.Current = &result.Points[count-1]
	} else {
		row, err := store.LatestBefore(ctx, node, now.Add(-deviceLoadRetention).UnixMilli()/deviceLoadMinuteMS, from)
		if err != nil {
			return result, err
		}
		if row != nil {
			result.Current = new(deviceLoadSample)
			if err := json.Unmarshal(row.Payload, result.Current); err != nil {
				return result, err
			}
		}
	}
	result.Stale = result.Current != nil && now.Sub(time.UnixMilli(result.Current.At)) > 3*deviceLoadSampleSeconds*time.Second
	return result, nil
}
