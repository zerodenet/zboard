package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"gorm.io/gorm"
)

const (
	nodeFlowCacheMaxActive = 512
	nodeFlowCacheMaxRecent = 512
)

type cachedNodeFlow struct {
	Record     zeroadapter.FlowRecord
	ObservedAt time.Time
}

type nodeFlowBucket struct {
	mu     sync.RWMutex
	active map[string]cachedNodeFlow
	recent map[string]cachedNodeFlow
}

type zeroNodeFlowCache struct {
	mu      sync.RWMutex
	buckets map[uint]*nodeFlowBucket
}

func newZeroNodeFlowCache() *zeroNodeFlowCache {
	return &zeroNodeFlowCache{buckets: make(map[uint]*nodeFlowBucket)}
}

func (c *zeroNodeFlowCache) bucket(nodeID uint) *nodeFlowBucket {
	c.mu.RLock()
	b := c.buckets[nodeID]
	c.mu.RUnlock()
	if b != nil {
		return b
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if b = c.buckets[nodeID]; b == nil {
		b = &nodeFlowBucket{
			active: make(map[string]cachedNodeFlow),
			recent: make(map[string]cachedNodeFlow),
		}
		c.buckets[nodeID] = b
	}
	return b
}

func (c *zeroNodeFlowCache) Observe(nodeID uint, eventType string, rec zeroadapter.FlowRecord, observedAt time.Time) {
	if nodeID == 0 || rec.FlowID == "" {
		return
	}
	if rec.Source != nil && rec.Source.MAC != "" {
		if norm, err := zeroadapter.NormalizeMACAddress(rec.Source.MAC); err == nil {
			rec.Source.MAC = norm
		}
	}
	b := c.bucket(nodeID)
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := cachedNodeFlow{Record: rec, ObservedAt: observedAt}
	if eventType == "flow.completed" || rec.State == "closed" || rec.State == "completed" {
		if existing, ok := b.active[rec.FlowID]; ok {
			mergeFlowRecordSource(&entry.Record, existing.Record)
			delete(b.active, rec.FlowID)
		}
		b.recent[rec.FlowID] = entry
		trimFlowMap(b.recent, nodeFlowCacheMaxRecent)
		return
	}
	if existing, ok := b.active[rec.FlowID]; ok {
		mergeFlowRecordSource(&entry.Record, existing.Record)
	}
	b.active[rec.FlowID] = entry
	trimFlowMap(b.active, nodeFlowCacheMaxActive)
}

func (c *zeroNodeFlowCache) Snapshot(nodeID uint, limit int) (active []zeroadapter.FlowRecord, recent []zeroadapter.FlowRecord) {
	active, recent, _ = c.snapshotWithTime(nodeID, limit)
	return
}

func (c *zeroNodeFlowCache) snapshotWithTime(nodeID uint, limit int) (active, recent []zeroadapter.FlowRecord, last *time.Time) {
	c.mu.RLock()
	b := c.buckets[nodeID]
	c.mu.RUnlock()
	if b == nil {
		return nil, nil, nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	activeEntries := make([]cachedNodeFlow, 0, len(b.active))
	for _, e := range b.active {
		activeEntries = append(activeEntries, e)
	}
	recentEntries := make([]cachedNodeFlow, 0, len(b.recent))
	for _, e := range b.recent {
		recentEntries = append(recentEntries, e)
	}
	sort.Slice(activeEntries, func(i, j int) bool { return activeEntries[i].ObservedAt.After(activeEntries[j].ObservedAt) })
	sort.Slice(recentEntries, func(i, j int) bool { return recentEntries[i].ObservedAt.After(recentEntries[j].ObservedAt) })
	if limit > 0 {
		if len(activeEntries) > limit {
			activeEntries = activeEntries[:limit]
		}
		if len(recentEntries) > limit {
			recentEntries = recentEntries[:limit]
		}
	}
	active = make([]zeroadapter.FlowRecord, 0, len(activeEntries))
	for _, e := range activeEntries {
		active = append(active, e.Record)
	}
	recent = make([]zeroadapter.FlowRecord, 0, len(recentEntries))
	for _, e := range recentEntries {
		recent = append(recent, e.Record)
	}
	for _, entries := range [][]cachedNodeFlow{activeEntries, recentEntries} {
		if len(entries) > 0 && (last == nil || entries[0].ObservedAt.After(*last)) {
			t := entries[0].ObservedAt
			last = &t
		}
	}
	return active, recent, last
}

func mergeFlowRecordSource(dst *zeroadapter.FlowRecord, prev zeroadapter.FlowRecord) {
	if prev.Source != nil {
		if dst.Source == nil {
			copied := *prev.Source
			dst.Source = &copied
		} else {
			if dst.Source.IP == "" {
				dst.Source.IP = prev.Source.IP
			}
			if dst.Source.Port == 0 {
				dst.Source.Port = prev.Source.Port
			}
			if dst.Source.MAC == "" {
				dst.Source.MAC = prev.Source.MAC
			}
			if dst.Source.ProcessName == "" {
				dst.Source.ProcessName = prev.Source.ProcessName
			}
			if dst.Source.ProcessPath == "" {
				dst.Source.ProcessPath = prev.Source.ProcessPath
			}
			if dst.Source.ProcessUID == nil && prev.Source.ProcessUID != nil {
				uid := *prev.Source.ProcessUID
				dst.Source.ProcessUID = &uid
			}
		}
	}
	if dst.Destination == nil && prev.Destination != nil {
		copied := *prev.Destination
		dst.Destination = &copied
	}
	if dst.InboundTag == "" {
		dst.InboundTag = prev.InboundTag
	}
	if dst.OutboundTag == "" {
		dst.OutboundTag = prev.OutboundTag
	}
}

func trimFlowMap(items map[string]cachedNodeFlow, maxSize int) {
	if len(items) <= maxSize {
		return
	}
	type pair struct {
		id string
		at time.Time
	}
	list := make([]pair, 0, len(items))
	for id, entry := range items {
		list = append(list, pair{id: id, at: entry.ObservedAt})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].at.Before(list[j].at) })
	remove := len(items) - maxSize
	for i := 0; i < remove; i++ {
		delete(items, list[i].id)
	}
}

func (h *handlers) nodeFlowCache() *zeroNodeFlowCache {
	h.nodeFlowsOnce.Do(func() {
		if h.nodeFlows == nil {
			h.nodeFlows = newZeroNodeFlowCache()
		}
	})
	return h.nodeFlows
}

func (h *handlers) observeZeroFlowEvent(nodeID uint, event zeroEventEnvelope) {
	if nodeID == 0 {
		return
	}
	rec, ok := parseZeroFlowRecordFromEvent(event)
	if !ok {
		return
	}
	observedAt := zeroEventTime(event, time.Now().UTC())
	h.nodeFlowCache().Observe(nodeID, event.EventType, rec, observedAt)
}

func parseZeroFlowRecordFromEvent(event zeroEventEnvelope) (zeroadapter.FlowRecord, bool) {
	if len(bytes.TrimSpace(event.Payload)) == 0 {
		return zeroadapter.FlowRecord{}, false
	}
	var entry zeroadapter.ControlFlowEntry
	if err := json.Unmarshal(event.Payload, &entry); err != nil {
		return zeroadapter.FlowRecord{}, false
	}
	rec := entry.Normalize()
	if rec == nil || rec.FlowID == "" {
		return zeroadapter.FlowRecord{}, false
	}
	if rec.State == "" {
		switch event.EventType {
		case "flow.started":
			rec.State = "active"
		case "flow.updated":
			rec.State = "active"
		case "flow.completed":
			rec.State = "closed"
		}
	}
	if rec.Auth == nil && strings.TrimSpace(event.PrincipalKey) != "" {
		rec.Auth = &zeroadapter.FlowAuth{PrincipalKey: strings.TrimSpace(event.PrincipalKey)}
	} else if rec.Auth != nil && rec.Auth.PrincipalKey == "" && strings.TrimSpace(event.PrincipalKey) != "" {
		rec.Auth.PrincipalKey = strings.TrimSpace(event.PrincipalKey)
	}
	if rec.UpdatedAtUnixMS == nil && event.OccurredAtUnixMillis > 0 {
		ts := event.OccurredAtUnixMillis
		rec.UpdatedAtUnixMS = &ts
	}
	return *rec, true
}

type nodeLANDeviceSummary struct {
	MAC             string   `json:"mac"`
	SourceIPs       []string `json:"source_ips"`
	ProcessUIDs     []uint32 `json:"process_uids"`
	ProcessNames    []string `json:"process_names"`
	Principals      []string `json:"principals"`
	ActiveFlowCount int      `json:"active_flow_count"`
	RecentFlowCount int      `json:"recent_flow_count"`
	BytesUp         int64    `json:"bytes_up"`
	BytesDown       int64    `json:"bytes_down"`
	TotalBytes      int64    `json:"total_bytes"`
	LastSeenUnixMS  int64    `json:"last_seen_unix_ms,omitempty"`
	PolicyActions   []string `json:"policy_actions"`
}

type nodeFlowsResponse struct {
	nodeFlowObservation
	ControlOnline bool                   `json:"control_online"`
	LastEvent     *time.Time             `json:"last_event,omitempty"`
	Partial       bool                   `json:"partial,omitempty"`
	NodeID        uint                   `json:"node_id"`
	Source        string                 `json:"source"`
	CapturedAt    time.Time              `json:"captured_at"`
	ActiveFlows   []nodeFlowItem         `json:"active_flows"`
	RecentFlows   []nodeFlowItem         `json:"recent_flows"`
	Devices       []nodeLANDeviceSummary `json:"devices"`
}

// NodeFlowsHandler returns live/recent flows (including `source.mac` and
// `source.process_uid`), batch-resolved user/subscription & forwarding route
// metadata, and a MAC-dimension LAN device view with current `source_mac`
// route policy status.
func (h *handlers) NodeFlowsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	node, err := h.loadNodeContext(r.Context(), nodeID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}
	limit := 100
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > 500 {
			BadRequest(w, "limit 必须是 1 到 500 之间的整数")
			return
		}
		limit = parsed
	}
	macFilter := ""
	if rawMAC := strings.TrimSpace(r.URL.Query().Get("mac")); rawMAC != "" {
		norm, err := zeroadapter.NormalizeMACAddress(rawMAC)
		if err != nil {
			BadRequest(w, err.Error())
			return
		}
		macFilter = norm
	}
	inboundFilter := strings.TrimSpace(r.URL.Query().Get("inbound"))
	userFilter := strings.TrimSpace(r.URL.Query().Get("user"))
	var subscriptionFilter uint
	if rawSub := strings.TrimSpace(r.URL.Query().Get("subscription_id")); rawSub != "" {
		parsed, err := strconv.ParseUint(rawSub, 10, strconv.IntSize)
		if err != nil || parsed == 0 {
			BadRequest(w, "subscription_id 必须是正整数")
			return
		}
		subscriptionFilter = uint(parsed)
	}

	var activeFlows, recentFlows []zeroadapter.FlowRecord
	source := "event_cache"
	var observation nodeFlowObservation
	session := h.controlLinkHub().Get(node.ID)
	if session != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		activeFlows, recentFlows, observation = readFlowObservation(ctx, session.Client(), limit, session.CoreInstanceID())
		cancel()
		if observation.live() {
			source = "control_link"
		}
	}

	// Priority 2: SSH stream-local control socket when reverse link is offline.
	if !observation.live() && r.URL.Query().Get("no_ssh") != "true" && h.validateNodeSSH(node) == nil {
		queryCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		queryCtx, releaseSSH := withSharedNodeSSH(queryCtx, node.ID)
		if sshSession, dialErr := (zeroKernelRemoteDialer{h: h, node: node}).Dial(queryCtx); dialErr == nil {
			if opener, ok := sshSession.(zeroadapter.ControlSocketOpener); ok {
				if conn, openErr := opener.OpenControlSocket(queryCtx, zeroControlSocket); openErr == nil {
					stop := context.AfterFunc(queryCtx, func() { _ = conn.Close() })
					client := zeroadapter.NewControlClient(conn)
					activeFlows, recentFlows, observation = readFlowObservation(queryCtx, client, limit, "")
					stop()
					_ = conn.Close()
					if observation.live() {
						source = "ssh_control_socket"
					}
				}
			}
			_ = sshSession.Close()
		}
		releaseSSH()
		cancel()
	}

	// Priority 3: Control-plane cached flow.* events.
	var lastEvent *time.Time
	if !observation.live() {
		activeFlows, recentFlows, lastEvent = h.nodeFlowCache().snapshotWithTime(node.ID, limit)
	}

	normalizeFlowMACs(activeFlows)
	normalizeFlowMACs(recentFlows)
	if macFilter != "" {
		activeFlows = filterFlowsByMAC(activeFlows, macFilter)
		recentFlows = filterFlowsByMAC(recentFlows, macFilter)
	}
	if activeFlows == nil {
		activeFlows = []zeroadapter.FlowRecord{}
	}
	if recentFlows == nil {
		recentFlows = []zeroadapter.FlowRecord{}
	}

	nodeCfg, _ := zeroadapter.ParseAndValidateNodeZeroConfig(node.Config)
	enrichedActive, enrichedRecent := observation.enrich(r.Context(), h.services, node, canViewFlowAccountIdentity(actor), activeFlows, recentFlows)
	enrichedActive = filterEnrichedFlows(enrichedActive, inboundFilter, userFilter, subscriptionFilter)
	enrichedRecent = filterEnrichedFlows(enrichedRecent, inboundFilter, userFilter, subscriptionFilter)

	redactedActive := make([]zeroadapter.FlowRecord, 0, len(enrichedActive))
	for _, item := range enrichedActive {
		redactedActive = append(redactedActive, item.FlowRecord)
	}
	redactedRecent := make([]zeroadapter.FlowRecord, 0, len(enrichedRecent))
	for _, item := range enrichedRecent {
		redactedRecent = append(redactedRecent, item.FlowRecord)
	}
	devices := aggregateLANDevices(redactedActive, redactedRecent, nodeCfg.RoutePolicy)

	OK(w, nodeFlowsResponse{
		NodeID:              node.ID,
		Source:              source,
		CapturedAt:          time.Now().UTC(),
		Partial:             observation.live() && len(observation.Failed) > 0,
		nodeFlowObservation: observation,
		ControlOnline:       session != nil,
		LastEvent:           lastEvent,
		ActiveFlows:         enrichedActive,
		RecentFlows:         enrichedRecent,
		Devices:             devices,
	})
}

func normalizeFlowMACs(flows []zeroadapter.FlowRecord) {
	for i := range flows {
		if flows[i].Source != nil && flows[i].Source.MAC != "" {
			if norm, err := zeroadapter.NormalizeMACAddress(flows[i].Source.MAC); err == nil {
				flows[i].Source.MAC = norm
			}
		}
	}
}

func filterFlowsByMAC(flows []zeroadapter.FlowRecord, targetMAC string) []zeroadapter.FlowRecord {
	out := make([]zeroadapter.FlowRecord, 0, len(flows))
	for _, f := range flows {
		if f.Source != nil && strings.EqualFold(f.Source.MAC, targetMAC) {
			out = append(out, f)
		}
	}
	return out
}

func aggregateLANDevices(active, recent []zeroadapter.FlowRecord, policy *zeroadapter.NodeRoutePolicy) []nodeLANDeviceSummary {
	type deviceAgg struct {
		mac       string
		ips       map[string]struct{}
		uids      map[uint32]struct{}
		procs     map[string]struct{}
		princs    map[string]struct{}
		activeCnt int
		recentCnt int
		bytesUp   int64
		bytesDown int64
		lastSeen  int64
	}
	byMAC := make(map[string]*deviceAgg)
	seenFlowID := make(map[string]struct{})
	ensure := func(mac string) *deviceAgg {
		agg := byMAC[mac]
		if agg == nil {
			agg = &deviceAgg{
				mac:    mac,
				ips:    make(map[string]struct{}),
				uids:   make(map[uint32]struct{}),
				procs:  make(map[string]struct{}),
				princs: make(map[string]struct{}),
			}
			byMAC[mac] = agg
		}
		return agg
	}
	ingest := func(list []zeroadapter.FlowRecord, isActive bool) {
		for _, flow := range list {
			if flow.Source == nil || strings.TrimSpace(flow.Source.MAC) == "" {
				continue
			}
			mac := strings.ToLower(strings.TrimSpace(flow.Source.MAC))
			agg := ensure(mac)
			if isActive {
				agg.activeCnt++
			} else {
				agg.recentCnt++
			}
			if ip := strings.TrimSpace(flow.Source.IP); ip != "" {
				agg.ips[ip] = struct{}{}
			}
			if flow.Source.ProcessUID != nil {
				agg.uids[*flow.Source.ProcessUID] = struct{}{}
			}
			if proc := strings.TrimSpace(flow.Source.ProcessName); proc != "" {
				agg.procs[proc] = struct{}{}
			}
			if flow.Auth != nil {
				if p := strings.TrimSpace(flow.Auth.Principal); p != "" {
					agg.princs[p] = struct{}{}
				} else if pk := strings.TrimSpace(flow.Auth.PrincipalKey); pk != "" {
					agg.princs[pk] = struct{}{}
				}
			}
			if flow.FlowID == "" {
				if flow.Traffic != nil {
					agg.bytesUp += flow.Traffic.BytesUp
					agg.bytesDown += flow.Traffic.BytesDown
				}
			} else if _, dup := seenFlowID[flow.FlowID]; !dup {
				seenFlowID[flow.FlowID] = struct{}{}
				if flow.Traffic != nil {
					agg.bytesUp += flow.Traffic.BytesUp
					agg.bytesDown += flow.Traffic.BytesDown
				}
			}
			for _, ts := range []*int64{flow.ClosedAtUnixMS, flow.UpdatedAtUnixMS, flow.StartedAtUnixMS} {
				if ts != nil && *ts > agg.lastSeen {
					agg.lastSeen = *ts
				}
			}
		}
	}
	ingest(active, true)
	ingest(recent, false)

	policyActionsByMAC := extractMACPolicyActions(policy)
	// Also include MACs that have explicit route rules even if currently idle.
	for mac := range policyActionsByMAC {
		ensure(mac)
	}

	result := make([]nodeLANDeviceSummary, 0, len(byMAC))
	for _, agg := range byMAC {
		ips := sortedMapKeys(agg.ips)
		procs := sortedMapKeys(agg.procs)
		princs := sortedMapKeys(agg.princs)
		uids := make([]uint32, 0, len(agg.uids))
		for uid := range agg.uids {
			uids = append(uids, uid)
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
		actions := policyActionsByMAC[agg.mac]
		if actions == nil {
			actions = []string{}
		}
		result = append(result, nodeLANDeviceSummary{
			MAC:             agg.mac,
			SourceIPs:       ips,
			ProcessUIDs:     uids,
			ProcessNames:    procs,
			Principals:      princs,
			ActiveFlowCount: agg.activeCnt,
			RecentFlowCount: agg.recentCnt,
			BytesUp:         agg.bytesUp,
			BytesDown:       agg.bytesDown,
			TotalBytes:      agg.bytesUp + agg.bytesDown,
			LastSeenUnixMS:  agg.lastSeen,
			PolicyActions:   actions,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ActiveFlowCount != result[j].ActiveFlowCount {
			return result[i].ActiveFlowCount > result[j].ActiveFlowCount
		}
		if result[i].TotalBytes != result[j].TotalBytes {
			return result[i].TotalBytes > result[j].TotalBytes
		}
		return result[i].MAC < result[j].MAC
	})
	return result
}

func extractMACPolicyActions(policy *zeroadapter.NodeRoutePolicy) map[string][]string {
	out := make(map[string][]string)
	if policy == nil {
		return out
	}
	for _, rule := range policy.Rules {
		macs := collectSourceMACsFromCondition(rule.Condition)
		if len(macs) == 0 {
			continue
		}
		actionLabel := formatZeroRouteAction(rule.Action)
		for _, mac := range macs {
			out[mac] = append(out[mac], actionLabel)
		}
	}
	return out
}

func collectSourceMACsFromCondition(cond map[string]any) []string {
	if cond == nil {
		return nil
	}
	kind, _ := cond["type"].(string)
	switch strings.TrimSpace(kind) {
	case "source_mac":
		list, _ := cond["values"].([]any)
		res := make([]string, 0, len(list))
		for _, item := range list {
			if raw, ok := item.(string); ok {
				if norm, err := zeroadapter.NormalizeMACAddress(raw); err == nil {
					res = append(res, norm)
				}
			}
		}
		return res
	case "all", "any":
		children, _ := cond["conditions"].([]any)
		var res []string
		for _, item := range children {
			if child, ok := item.(map[string]any); ok {
				res = append(res, collectSourceMACsFromCondition(child)...)
			}
		}
		return res
	default:
		return nil
	}
}

func formatZeroRouteAction(action map[string]any) string {
	if action == nil {
		return "unknown"
	}
	kind, _ := action["type"].(string)
	if kind == "route" {
		if ob, _ := action["outbound"].(string); strings.TrimSpace(ob) != "" {
			return "route:" + strings.TrimSpace(ob)
		}
	}
	return strings.TrimSpace(kind)
}

func sortedMapKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
