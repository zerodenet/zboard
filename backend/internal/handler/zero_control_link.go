package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	zeroadapter "github.com/zerodenet/zboard/backend/internal/adapters/zero"
	"github.com/zerodenet/zboard/backend/internal/model"
)

const (
	zeroControlLinkMaxMessageBytes   = 16 << 20
	zeroControlLinkReadTimeout       = 90 * time.Second
	zeroControlLinkWriteTimeout      = 15 * time.Second
	zeroControlLinkHeartbeatInterval = 30 * time.Second
)

type zeroControlLinkApplied struct {
	ConfigSHA      string
	CoreInstanceID string
	At             time.Time
}

type zeroControlLinkCapability struct {
	BinarySHA256  string
	Supported     bool
	Extended      bool
	ExtendedKnown bool
	Detour        bool
	DetourKnown   bool
}

type zeroControlLinkStatus struct {
	Online                     bool
	ConnectedAt                *time.Time
	CoreInstanceID             string
	Version                    string
	Healthy                    *bool
	Health                     *zeroadapter.ControlHealth
	ConfigRevision             uint64
	HealthAnnounced            bool
	HealthUpdatedAt            *time.Time
	ControlLink                *zeroadapter.ControlLinkSnapshot
	Features                   []string
	MaintenanceNotifySupported bool
}

type nodeExternalProbeCache struct {
	Summary   nodeExternalProbeSummary
	ByRoute   map[string]nodeExternalProbeResult
	CheckedAt time.Time
}

type nodeLastAnomalyRecord struct {
	Status         string
	Reason         string
	Summary        string
	NextStep       string
	EvidenceSource string
	CheckedAt      time.Time
}

type zeroControlLinkHub struct {
	mu             sync.RWMutex
	sessions       map[uint]*zeroControlLinkSession
	applied        map[uint]zeroControlLinkApplied
	capabilities   map[uint]zeroControlLinkCapability
	diagnostics    map[uint]nodeDiagnosticSnapshot
	lastAnomalies  map[uint]nodeLastAnomalyRecord
	externalProbes map[uint]nodeExternalProbeCache
}

func newZeroControlLinkHub() *zeroControlLinkHub {
	return &zeroControlLinkHub{
		sessions:       make(map[uint]*zeroControlLinkSession),
		applied:        make(map[uint]zeroControlLinkApplied),
		capabilities:   make(map[uint]zeroControlLinkCapability),
		diagnostics:    make(map[uint]nodeDiagnosticSnapshot),
		lastAnomalies:  make(map[uint]nodeLastAnomalyRecord),
		externalProbes: make(map[uint]nodeExternalProbeCache),
	}
}

func (hub *zeroControlLinkHub) Register(nodeID uint, session *zeroControlLinkSession) {
	hub.mu.Lock()
	previous := hub.sessions[nodeID]
	hub.sessions[nodeID] = session
	hub.mu.Unlock()
	if previous != nil && previous != session {
		previous.Close(websocket.CloseGoingAway, "replaced by newer control link")
	}
}

func (hub *zeroControlLinkHub) Unregister(nodeID uint, session *zeroControlLinkSession) {
	hub.mu.Lock()
	if hub.sessions[nodeID] == session {
		delete(hub.sessions, nodeID)
	}
	hub.mu.Unlock()
}

func (hub *zeroControlLinkHub) Get(nodeID uint) *zeroControlLinkSession {
	hub.mu.RLock()
	session := hub.sessions[nodeID]
	hub.mu.RUnlock()
	if session == nil || session.IsClosed() {
		return nil
	}
	return session
}

func (hub *zeroControlLinkHub) Status(nodeID uint) zeroControlLinkStatus {
	session := hub.Get(nodeID)
	if session == nil {
		return zeroControlLinkStatus{}
	}
	return session.Status()
}

func (hub *zeroControlLinkHub) RecordDiagnostic(nodeID uint, snapshot *nodeDiagnosticSnapshot) {
	if nodeID == 0 || snapshot == nil {
		return
	}
	hub.mu.Lock()
	if hub.diagnostics == nil {
		hub.diagnostics = make(map[uint]nodeDiagnosticSnapshot)
	}
	if hub.lastAnomalies == nil {
		hub.lastAnomalies = make(map[uint]nodeLastAnomalyRecord)
	}
	switch {
	case snapshot.Status == nodeDiagnosticError || snapshot.Status == nodeDiagnosticDegraded || snapshot.LegacyIsolationWithoutDetails:
		checkedAt := time.Now().UTC()
		if snapshot.CheckedAt != nil && !snapshot.CheckedAt.IsZero() {
			checkedAt = snapshot.CheckedAt.UTC()
		}
		hub.lastAnomalies[nodeID] = nodeLastAnomalyRecord{
			Status:         snapshot.Status,
			Reason:         snapshot.Reason,
			Summary:        snapshot.Summary,
			NextStep:       snapshot.NextStep,
			EvidenceSource: snapshot.EvidenceSource,
			CheckedAt:      checkedAt,
		}
		snapshot.LastAnomalySummary = ""
		snapshot.LastAnomalyReason = ""
		snapshot.LastAnomalyAt = nil
	case hasConfirmedHealthySnapshot(*snapshot):
		delete(hub.lastAnomalies, nodeID)
		snapshot.LastAnomalySummary = ""
		snapshot.LastAnomalyReason = ""
		snapshot.LastAnomalyAt = nil
	default:
		if prev, ok := hub.lastAnomalies[nodeID]; ok {
			attachLastAnomalyToSnapshot(snapshot, prev)
		}
	}
	hub.diagnostics[nodeID] = cloneNodeDiagnosticSnapshot(*snapshot)
	hub.mu.Unlock()
}

func (hub *zeroControlLinkHub) LastDiagnostic(nodeID uint) *nodeDiagnosticSnapshot {
	if nodeID == 0 {
		return nil
	}
	hub.mu.RLock()
	snap, ok := hub.diagnostics[nodeID]
	hub.mu.RUnlock()
	if !ok {
		return nil
	}
	copied := cloneNodeDiagnosticSnapshot(snap)
	return &copied
}

func (hub *zeroControlLinkHub) LastAnomaly(nodeID uint) *nodeLastAnomalyRecord {
	if nodeID == 0 {
		return nil
	}
	hub.mu.RLock()
	rec, ok := hub.lastAnomalies[nodeID]
	hub.mu.RUnlock()
	if !ok {
		return nil
	}
	copied := rec
	return &copied
}

func (hub *zeroControlLinkHub) RecordExternalProbe(nodeID uint, snapshot nodeDiagnosticSnapshot) {
	if nodeID == 0 || snapshot.ExternalProbe == nil || !snapshot.ExternalProbe.Attempted {
		return
	}
	checkedAt := time.Now().UTC()
	if snapshot.ExternalProbe.CheckedAt != nil && !snapshot.ExternalProbe.CheckedAt.IsZero() {
		checkedAt = snapshot.ExternalProbe.CheckedAt.UTC()
	}
	summaryCopy := *snapshot.ExternalProbe
	summaryCopy.CheckedAt = &checkedAt
	byRoute := make(map[string]nodeExternalProbeResult, len(snapshot.Protocols))
	for _, p := range snapshot.Protocols {
		if p.ExternalProbe == nil {
			continue
		}
		epCopy := *p.ExternalProbe
		if p.ExternalProbe.CheckedAt != nil {
			t := *p.ExternalProbe.CheckedAt
			epCopy.CheckedAt = &t
		}
		if p.ExternalProbe.LatencyMS != nil {
			v := *p.ExternalProbe.LatencyMS
			epCopy.LatencyMS = &v
		}
		byRoute[diagnosticRouteKey(p)] = epCopy
	}
	hub.mu.Lock()
	if hub.externalProbes == nil {
		hub.externalProbes = make(map[uint]nodeExternalProbeCache)
	}
	hub.externalProbes[nodeID] = nodeExternalProbeCache{
		Summary:   summaryCopy,
		ByRoute:   byRoute,
		CheckedAt: checkedAt,
	}
	hub.mu.Unlock()
}

func (hub *zeroControlLinkHub) LastExternalProbe(nodeID uint) *nodeExternalProbeCache {
	if nodeID == 0 {
		return nil
	}
	hub.mu.RLock()
	cache, ok := hub.externalProbes[nodeID]
	hub.mu.RUnlock()
	if !ok {
		return nil
	}
	summaryCopy := cache.Summary
	if cache.Summary.CheckedAt != nil {
		t := *cache.Summary.CheckedAt
		summaryCopy.CheckedAt = &t
	}
	byRoute := make(map[string]nodeExternalProbeResult, len(cache.ByRoute))
	for k, v := range cache.ByRoute {
		cp := v
		if v.CheckedAt != nil {
			t := *v.CheckedAt
			cp.CheckedAt = &t
		}
		if v.LatencyMS != nil {
			l := *v.LatencyMS
			cp.LatencyMS = &l
		}
		byRoute[k] = cp
	}
	return &nodeExternalProbeCache{
		Summary:   summaryCopy,
		ByRoute:   byRoute,
		CheckedAt: cache.CheckedAt,
	}
}

func (hub *zeroControlLinkHub) ClearDiagnostic(nodeID uint) {
	if nodeID == 0 {
		return
	}
	hub.mu.Lock()
	delete(hub.diagnostics, nodeID)
	delete(hub.lastAnomalies, nodeID)
	delete(hub.externalProbes, nodeID)
	hub.mu.Unlock()
}

func (hub *zeroControlLinkHub) SupportsMaintenanceNotify(nodeID uint) bool {
	session := hub.Get(nodeID)
	if session == nil {
		return false
	}
	return session.SupportsMaintenanceNotify()
}

// SupportsMaintenanceNotifyFresh checks whether the active reverse control-link
// session advertises `maintenance.notify.v1`, querying live capabilities once
// if not yet observed on this session (e.g., when `binding.json` was written
// last after `zero.service` started during first install).
func (hub *zeroControlLinkHub) SupportsMaintenanceNotifyFresh(ctx context.Context, nodeID uint) bool {
	session := hub.Get(nodeID)
	if session == nil {
		return false
	}
	// Always refresh capabilities from the live session rather than trusting
	// stale cached `true`, so removal or change of host `binding.json` is
	// reflected immediately.
	if _, err := session.RefreshCapabilities(ctx); err != nil {
		return false
	}
	return session.SupportsMaintenanceNotify()
}

func (hub *zeroControlLinkHub) OnlineNodeIDs() []uint {
	hub.mu.RLock()
	ids := make([]uint, 0, len(hub.sessions))
	for nodeID, session := range hub.sessions {
		if session != nil && !session.IsClosed() {
			ids = append(ids, nodeID)
		}
	}
	hub.mu.RUnlock()
	return ids
}

func (hub *zeroControlLinkHub) NodeIDsMatchingVersion(needle string) []uint {
	normalized := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(needle)), "v")
	if normalized == "" {
		return nil
	}
	hub.mu.RLock()
	sessions := make(map[uint]*zeroControlLinkSession, len(hub.sessions))
	for nodeID, session := range hub.sessions {
		if session != nil && !session.IsClosed() {
			sessions[nodeID] = session
		}
	}
	hub.mu.RUnlock()
	ids := make([]uint, 0)
	for nodeID, session := range sessions {
		version := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(session.Status().Version)), "v")
		if version != "" && strings.Contains(version, normalized) {
			ids = append(ids, nodeID)
		}
	}
	return ids
}

func (hub *zeroControlLinkHub) Disconnect(nodeID uint) {
	hub.mu.Lock()
	session := hub.sessions[nodeID]
	delete(hub.sessions, nodeID)
	delete(hub.applied, nodeID)
	hub.mu.Unlock()
	if session != nil {
		session.Close(websocket.ClosePolicyViolation, "credential invalidated")
	}
}

func (hub *zeroControlLinkHub) CloseAll() {
	hub.mu.Lock()
	sessions := make([]*zeroControlLinkSession, 0, len(hub.sessions))
	for nodeID, session := range hub.sessions {
		sessions = append(sessions, session)
		delete(hub.sessions, nodeID)
	}
	hub.mu.Unlock()
	for _, session := range sessions {
		session.Close(websocket.CloseGoingAway, "server shutting down")
	}
}

func (hub *zeroControlLinkHub) MarkApplied(nodeID uint, sha, coreInstanceID string, at time.Time) {
	if nodeID == 0 || sha == "" || coreInstanceID == "" {
		return
	}
	hub.mu.Lock()
	hub.applied[nodeID] = zeroControlLinkApplied{ConfigSHA: sha, CoreInstanceID: coreInstanceID, At: at}
	hub.mu.Unlock()
}

func (hub *zeroControlLinkHub) MatchesApplied(nodeID uint, sha, coreInstanceID string) bool {
	if nodeID == 0 || sha == "" || coreInstanceID == "" {
		return false
	}
	hub.mu.RLock()
	record, ok := hub.applied[nodeID]
	hub.mu.RUnlock()
	return ok && record.ConfigSHA == sha && record.CoreInstanceID == coreInstanceID
}

func (hub *zeroControlLinkHub) SetCapability(nodeID uint, binarySHA string, supported bool, extended ...bool) {
	if nodeID == 0 || binarySHA == "" {
		return
	}
	hub.mu.Lock()
	existing := hub.capabilities[nodeID]
	capRecord := zeroControlLinkCapability{
		BinarySHA256: strings.ToLower(binarySHA),
		Supported:    supported,
	}
	if existing.BinarySHA256 == capRecord.BinarySHA256 {
		capRecord.Extended = existing.Extended
		capRecord.ExtendedKnown = existing.ExtendedKnown
		capRecord.Detour = existing.Detour
		capRecord.DetourKnown = existing.DetourKnown
	}
	if len(extended) > 0 {
		capRecord.Extended = extended[0]
		capRecord.ExtendedKnown = true
	}
	if len(extended) > 1 {
		capRecord.Detour = extended[1]
		capRecord.DetourKnown = true
	}
	hub.capabilities[nodeID] = capRecord
	hub.mu.Unlock()
}

func (hub *zeroControlLinkHub) SetDetourCapability(nodeID uint, binarySHA string, supported bool) {
	if nodeID == 0 || binarySHA == "" {
		return
	}
	lowerSHA := strings.ToLower(binarySHA)
	hub.mu.Lock()
	record := hub.capabilities[nodeID]
	if record.BinarySHA256 != lowerSHA {
		record = zeroControlLinkCapability{BinarySHA256: lowerSHA, Supported: true}
	}
	record.Detour = supported
	record.DetourKnown = true
	hub.capabilities[nodeID] = record
	hub.mu.Unlock()
}

func (hub *zeroControlLinkHub) DetourCapability(nodeID uint, binarySHA string) (supported bool, known bool) {
	if nodeID == 0 || binarySHA == "" {
		return false, false
	}
	hub.mu.RLock()
	record, ok := hub.capabilities[nodeID]
	hub.mu.RUnlock()
	if !ok || record.BinarySHA256 != strings.ToLower(binarySHA) || !record.DetourKnown {
		return false, false
	}
	return record.Detour, true
}

func (hub *zeroControlLinkHub) Capability(nodeID uint, binarySHA string) (supported bool, known bool) {
	if nodeID == 0 || binarySHA == "" {
		return false, false
	}
	hub.mu.RLock()
	record, ok := hub.capabilities[nodeID]
	hub.mu.RUnlock()
	if !ok || record.BinarySHA256 != strings.ToLower(binarySHA) {
		return false, false
	}
	return record.Supported, true
}

func (hub *zeroControlLinkHub) ExtendedCapability(nodeID uint, binarySHA string) (supported bool, known bool) {
	if nodeID == 0 || binarySHA == "" {
		return false, false
	}
	hub.mu.RLock()
	record, ok := hub.capabilities[nodeID]
	hub.mu.RUnlock()
	if !ok || record.BinarySHA256 != strings.ToLower(binarySHA) || !record.ExtendedKnown {
		return false, false
	}
	return record.Extended, true
}

type zeroControlLinkSession struct {
	nodeID                     uint
	assetTag                   string
	sourceID                   string
	metaMu                     sync.RWMutex
	apiID                      string
	kernelVersion              string
	coreInstanceID             string
	healthy                    *bool
	lastHealth                 *zeroadapter.ControlHealth
	configRevision             uint64
	healthAnnounced            bool
	healthUpdatedAt            *time.Time
	controlLink                *zeroadapter.ControlLinkSnapshot
	features                   []string
	maintenanceNotifySupported bool
	connectedAt                time.Time
	lastSeenUnixMS             atomic.Int64

	conn      *websocket.Conn
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[uint64]chan []byte
	nextID    atomic.Uint64

	closed    chan struct{}
	closeOnce sync.Once
}

func newZeroControlLinkSession(nodeID uint, assetTag, sourceID, apiID, kernelVersion, coreInstanceID string, conn *websocket.Conn) *zeroControlLinkSession {
	now := time.Now().UTC()
	s := &zeroControlLinkSession{
		nodeID:         nodeID,
		assetTag:       assetTag,
		sourceID:       sourceID,
		apiID:          apiID,
		kernelVersion:  kernelVersion,
		coreInstanceID: coreInstanceID,
		connectedAt:    now,
		conn:           conn,
		pending:        make(map[uint64]chan []byte),
		closed:         make(chan struct{}),
	}
	s.lastSeenUnixMS.Store(now.UnixMilli())
	return s
}

func (s *zeroControlLinkSession) KernelVersion() string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	return s.kernelVersion
}

func (s *zeroControlLinkSession) ConnectedAt() time.Time {
	return s.connectedAt
}

func (s *zeroControlLinkSession) CoreInstanceID() string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	return s.coreInstanceID
}

func (s *zeroControlLinkSession) RecordCapabilities(caps zeroadapter.ControlCapabilities) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if len(caps.Features) > 0 {
		s.features = append([]string(nil), caps.Features...)
	}
	s.maintenanceNotifySupported = caps.SupportsMaintenanceNotify()
}

func (s *zeroControlLinkSession) SupportsMaintenanceNotify() bool {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	return s.maintenanceNotifySupported
}

// RefreshCapabilities queries `capabilities` live on this active reverse control
// session and updates the cached feature set (including `maintenance.notify.v1`).
func (s *zeroControlLinkSession) RefreshCapabilities(ctx context.Context) (zeroadapter.ControlCapabilities, error) {
	if s == nil || s.IsClosed() {
		return zeroadapter.ControlCapabilities{}, zeroadapter.ErrControlTransport
	}
	if ctx == nil {
		ctx = context.Background()
	}
	capCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	caps, err := s.Client().CapabilitiesContext(capCtx)
	if err != nil {
		return zeroadapter.ControlCapabilities{}, err
	}
	s.RecordCapabilities(caps)
	return caps, nil
}

func (s *zeroControlLinkSession) HasHealth() bool {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	return s.lastHealth != nil
}

func (s *zeroControlLinkSession) RecordHealth(health zeroadapter.ControlHealth, announced bool) {
	s.RecordHealthAt(health, announced, time.Now().UTC())
}

func (s *zeroControlLinkSession) RecordHealthAt(health zeroadapter.ControlHealth, announced bool, now time.Time) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cloned := health.Clone()
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if cloned.APIID != "" {
		s.apiID = cloned.APIID
	}
	if v := strings.TrimSpace(cloned.EngineBuildID); v != "" {
		s.kernelVersion = v
	} else if v := strings.TrimSpace(cloned.Version); v != "" {
		s.kernelVersion = v
	}
	if cloned.CoreInstanceID != "" {
		s.coreInstanceID = cloned.CoreInstanceID
	}
	if cloned.ConfigRevision > 0 {
		s.configRevision = cloned.ConfigRevision
	}
	hVal := cloned.IsHealthy()
	s.healthy = &hVal
	s.lastHealth = &cloned
	if announced {
		s.healthAnnounced = true
	}
	ts := now.UTC()
	s.healthUpdatedAt = &ts
	if cloned.ControlLink != nil {
		s.controlLink = cloned.ControlLink
	}
}

func (s *zeroControlLinkSession) Status() zeroControlLinkStatus {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()
	connectedAt := s.connectedAt
	status := zeroControlLinkStatus{
		Online:                     true,
		ConnectedAt:                &connectedAt,
		CoreInstanceID:             s.coreInstanceID,
		Version:                    s.kernelVersion,
		ConfigRevision:             s.configRevision,
		HealthAnnounced:            s.healthAnnounced,
		MaintenanceNotifySupported: s.maintenanceNotifySupported,
	}
	if len(s.features) > 0 {
		status.Features = append([]string(nil), s.features...)
	}
	if s.healthy != nil {
		v := *s.healthy
		status.Healthy = &v
	}
	if s.lastHealth != nil {
		cloned := s.lastHealth.Clone()
		status.Health = &cloned
	}
	if s.healthUpdatedAt != nil {
		t := *s.healthUpdatedAt
		status.HealthUpdatedAt = &t
	}
	if s.controlLink != nil {
		copied := *s.controlLink
		if s.controlLink.ActiveSubscription != nil {
			subCopy := *s.controlLink.ActiveSubscription
			if s.controlLink.ActiveSubscription.Events != nil {
				subCopy.Events = append([]string(nil), s.controlLink.ActiveSubscription.Events...)
			}
			copied.ActiveSubscription = &subCopy
		}
		if s.controlLink.ConnectedSinceUnixMS != nil {
			v := *s.controlLink.ConnectedSinceUnixMS
			copied.ConnectedSinceUnixMS = &v
		}
		if s.controlLink.NextBackoffMS != nil {
			v := *s.controlLink.NextBackoffMS
			copied.NextBackoffMS = &v
		}
		status.ControlLink = &copied
	}
	return status
}

func (s *zeroControlLinkSession) IsClosed() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

func (s *zeroControlLinkSession) Close(code int, reason string) {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.writeMu.Lock()
		_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(2*time.Second))
		s.writeMu.Unlock()
		_ = s.conn.Close()

		s.pendingMu.Lock()
		for id, ch := range s.pending {
			close(ch)
			delete(s.pending, id)
		}
		s.pendingMu.Unlock()
	})
}

func (s *zeroControlLinkSession) Client() *zeroadapter.ControlClient {
	return zeroadapter.NewFrameControlClient(s.RoundTrip)
}

// RoundTrip sends one Zero `ControlRequest` JSON text frame and awaits the
// matching `ApiResponse` frame correlated by an internally allocated wire ID
// so concurrent ControlClient instances never collide on sequence numbers.
func (s *zeroControlLinkSession) RoundTrip(ctx context.Context, request map[string]any) ([]byte, error) {
	if s.IsClosed() {
		return nil, zeroadapter.ErrControlTransport
	}
	wireID := s.nextID.Add(1)
	origID := request["id"]

	wireReq := make(map[string]any, len(request))
	for k, v := range request {
		wireReq[k] = v
	}
	wireReq["id"] = wireID
	payload, err := json.Marshal(wireReq)
	if err != nil {
		return nil, err
	}

	replyCh := make(chan []byte, 1)
	s.pendingMu.Lock()
	if s.IsClosed() {
		s.pendingMu.Unlock()
		return nil, zeroadapter.ErrControlTransport
	}
	s.pending[wireID] = replyCh
	s.pendingMu.Unlock()

	defer func() {
		s.pendingMu.Lock()
		delete(s.pending, wireID)
		s.pendingMu.Unlock()
	}()

	writeDeadline := time.Now().Add(zeroControlLinkWriteTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(writeDeadline) {
		writeDeadline = d
	}
	s.writeMu.Lock()
	_ = s.conn.SetWriteDeadline(writeDeadline)
	writeErr := s.conn.WriteMessage(websocket.TextMessage, payload)
	s.writeMu.Unlock()
	if writeErr != nil {
		s.Close(websocket.CloseAbnormalClosure, "write failed")
		return nil, writeErr
	}

	select {
	case raw, ok := <-replyCh:
		if !ok {
			return nil, zeroadapter.ErrControlTransport
		}
		return rewriteControlResponseID(raw, origID), nil
	case <-s.closed:
		select {
		case raw, ok := <-replyCh:
			if ok {
				return rewriteControlResponseID(raw, origID), nil
			}
		default:
		}
		return nil, zeroadapter.ErrControlTransport
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func rewriteControlResponseID(raw []byte, origID any) []byte {
	if origID == nil {
		return raw
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return raw
	}
	encodedID, err := json.Marshal(origID)
	if err != nil {
		return raw
	}
	obj["id"] = encodedID
	rewritten, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return rewritten
}

func parseControlLinkPushedEvent(data []byte) (zeroEventEnvelope, bool) {
	var wrapper struct {
		Type  string          `json:"type"`
		Event json.RawMessage `json:"event"`
	}
	if json.Unmarshal(data, &wrapper) == nil && len(wrapper.Event) > 0 && string(wrapper.Event) != "null" {
		var env zeroEventEnvelope
		if json.Unmarshal(wrapper.Event, &env) == nil && strings.TrimSpace(env.EventType) != "" {
			return env, true
		}
	}
	var direct zeroEventEnvelope
	if json.Unmarshal(data, &direct) == nil && strings.TrimSpace(direct.EventType) != "" && (direct.SchemaID == "" || isSupportedZeroEventSchema(direct.SchemaID)) {
		return direct, true
	}
	return zeroEventEnvelope{}, false
}

func (s *zeroControlLinkSession) runReadLoop(onActivity func(time.Time, string), onHealth func(zeroadapter.ControlHealth), onEvent func(zeroEventEnvelope)) {
	defer s.Close(websocket.CloseNormalClosure, "read loop exited")
	s.conn.SetReadLimit(zeroControlLinkMaxMessageBytes)
	_ = s.conn.SetReadDeadline(time.Now().Add(zeroControlLinkReadTimeout))

	var lastTouch atomic.Int64
	touch := func() {
		now := time.Now().UTC()
		ms := now.UnixMilli()
		s.lastSeenUnixMS.Store(ms)
		_ = s.conn.SetReadDeadline(now.Add(zeroControlLinkReadTimeout))
		if onActivity != nil {
			prev := lastTouch.Load()
			if ms-prev >= zeroControlLinkHeartbeatInterval.Milliseconds() && lastTouch.CompareAndSwap(prev, ms) {
				onActivity(now, s.KernelVersion())
			}
		}
	}

	s.conn.SetPingHandler(func(appData string) error {
		touch()
		s.writeMu.Lock()
		err := s.conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(5*time.Second))
		s.writeMu.Unlock()
		return err
	})
	s.conn.SetPongHandler(func(string) error {
		touch()
		return nil
	})

	for {
		msgType, data, err := s.conn.ReadMessage()
		if err != nil {
			return
		}
		touch()
		if msgType != websocket.TextMessage && msgType != websocket.BinaryMessage {
			continue
		}
		var header struct {
			ID *uint64 `json:"id"`
		}
		if json.Unmarshal(data, &header) != nil {
			continue
		}
		if header.ID == nil {
			// Handle Zero's proactive `announce_health_on_connect` frame (`id: null`,
			// standard `ApiResponse` carrying `QueryResponse::Health`) as well as
			// `auto_subscribe_events` server-pushed event frames without treating
			// them as unknown request IDs.
			if health, ok := zeroadapter.ParseControlHealthAnnouncement(data); ok {
				s.RecordHealth(health, true)
				if onHealth != nil {
					onHealth(health)
				}
				continue
			}
			if event, ok := parseControlLinkPushedEvent(data); ok {
				if onEvent != nil {
					onEvent(event)
				}
			}
			continue
		}
		s.pendingMu.Lock()
		ch := s.pending[*header.ID]
		if ch != nil {
			delete(s.pending, *header.ID)
		}
		s.pendingMu.Unlock()
		if ch != nil {
			copyBuf := append([]byte(nil), data...)
			select {
			case ch <- copyBuf:
			default:
			}
		}
	}
}

func (h *handlers) controlLinkHub() *zeroControlLinkHub {
	h.controlLinkOnce.Do(func() {
		if h.controlLink == nil {
			h.controlLink = newZeroControlLinkHub()
		}
	})
	return h.controlLink
}

// ZeroControlLinkWSHandler accepts outbound reverse control-link connections
// dialed by Zero kernels configured with `api.control.connect` (WebSocket).
func (h *handlers) ZeroControlLinkWSHandler(w http.ResponseWriter, r *http.Request) {
	sourceID := strings.TrimSpace(r.Header.Get("X-Zero-Source-Id"))
	if sourceID == "" {
		sourceID = strings.TrimSpace(r.URL.Query().Get("source_id"))
	}
	if sourceID == "" {
		BadRequest(w, "missing X-Zero-Source-Id")
		return
	}
	apiID := strings.TrimSpace(r.Header.Get("X-Zero-Api-Id"))
	if apiID != "" && apiID != "zero.api.v1" && apiID != "zero.api.v2" {
		BadRequest(w, "unsupported X-Zero-Api-Id")
		return
	}
	eventNode, err := h.authenticateZeroEvent(r, sourceID)
	if err != nil {
		Unauthorized(w, err.Error())
		return
	}

	kernelVersion := strings.TrimSpace(r.Header.Get("X-Zero-Version"))
	coreInstanceID := strings.TrimSpace(r.Header.Get("X-Zero-Core-Instance-Id"))

	upgrader := websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		// Zero kernels connect programmatically with Bearer credentials, never browser cookies.
		CheckOrigin: func(*http.Request) bool { return true },
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	session := newZeroControlLinkSession(eventNode.ID, eventNode.AssetTag, sourceID, apiID, kernelVersion, coreInstanceID, conn)
	hub := h.controlLinkHub()
	hub.Register(eventNode.ID, session)
	defer hub.Unregister(eventNode.ID, session)

	touchDB := func(at time.Time, ver string) {
		version := strings.TrimSpace(ver)
		if version == "" {
			version = kernelVersion
		}
		go func() {
			touchCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = h.services.TouchControlLink(touchCtx, eventNode.ID, at, version)
		}()
	}
	touchDB(session.connectedAt, kernelVersion)

	// Asynchronously inspect zero.api.v2 capabilities (including maintenance.notify.v1)
	// once the session read loop is running so UI and upgrade orchestration know
	// immediately whether SSH-free maintenance is supported.
	go func() {
		capCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		select {
		case <-session.closed:
			return
		case <-time.After(100 * time.Millisecond):
		}
		if caps, err := session.Client().CapabilitiesContext(capCtx); err == nil {
			session.RecordCapabilities(caps)
		}
		// Immediately reconcile any awaiting_verification / unknown maintenance
		// operation on this node using fresh post-activation session evidence.
		recCtx, recCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer recCancel()
		_ = h.reconcilePendingMaintenanceForNode(recCtx, eventNode.ID)
		// If the kernel did not announce health on connect, capture one bounded
		// initial health snapshot so node list/detail reflect per-inbound state.
		if !session.HasHealth() && !session.IsClosed() {
			healthCtx, healthCancel := context.WithTimeout(context.Background(), 2*time.Second)
			if health, err := session.Client().HealthContext(healthCtx); err == nil {
				session.RecordHealth(health, false)
			}
			healthCancel()
		}
	}()

	onHealth := func(health zeroadapter.ControlHealth) {
		ver := strings.TrimSpace(health.EngineBuildID)
		if ver == "" {
			ver = strings.TrimSpace(health.Version)
		}
		touchDB(time.Now().UTC(), ver)
	}
	onEvent := func(event zeroEventEnvelope) {
		switch event.EventType {
		case "flow.started", "flow.updated", "flow.completed":
			h.observeZeroFlowEvent(eventNode.ID, event)
		case zeroadapter.DeviceLoadEvent:
			if sample, err := parseDeviceLoadSample(event); err == nil {
				go func() {
					recCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					_ = h.recordDeviceLoad(recCtx, eventNode, sample, time.Now().UTC())
				}()
			}
		}
	}

	session.runReadLoop(touchDB, onHealth, onEvent)
}

func (h *handlers) controlLinkDetourSuppressed(node model.Node, probe kernelProbe) bool {
	hub := h.controlLinkHub()
	if probe.ControlLinkDetourKnown {
		if probe.BinarySHA256 != "" {
			hub.SetDetourCapability(node.ID, probe.BinarySHA256, probe.ControlLinkDetour)
		}
		return !probe.ControlLinkDetour
	}
	if probe.BinarySHA256 != "" {
		if supported, known := hub.DetourCapability(node.ID, probe.BinarySHA256); known {
			return !supported
		}
	}
	return false
}

func (h *handlers) controlLinkForPublication(node model.Node, probe kernelProbe) (bool, bool) {
	hub := h.controlLinkHub()
	if probe.ControlLinkKnown {
		if probe.BinarySHA256 != "" {
			if probe.ControlLinkExtendedKnown {
				hub.SetCapability(node.ID, probe.BinarySHA256, probe.ControlLink, probe.ControlLinkExtended)
			} else {
				hub.SetCapability(node.ID, probe.BinarySHA256, probe.ControlLink)
			}
		}
		suppressExtended := probe.ControlLinkExtendedKnown && !probe.ControlLinkExtended
		return probe.ControlLink, suppressExtended
	}
	if hub.Get(node.ID) != nil {
		if probe.BinarySHA256 != "" {
			if ext, extKnown := hub.ExtendedCapability(node.ID, probe.BinarySHA256); extKnown {
				return true, !ext
			}
			hub.SetCapability(node.ID, probe.BinarySHA256, true)
		}
		return true, false
	}
	if probe.BinarySHA256 != "" {
		if supported, known := hub.Capability(node.ID, probe.BinarySHA256); known {
			ext, extKnown := hub.ExtendedCapability(node.ID, probe.BinarySHA256)
			return supported, extKnown && !ext
		}
	}
	return false, false
}

// publishViaControlLink applies a compiled Zero runtime configuration directly
// over an active outbound reverse control-link session without dialing SSH.
func publishViaControlLink(ctx context.Context, hub *zeroControlLinkHub, session *zeroControlLinkSession, runtimeConfig []byte, configSHA string) (zeroadapter.ConfigurationPublishResult, error) {
	if session == nil || session.IsClosed() {
		return zeroadapter.ConfigurationPublishResult{}, zeroadapter.ErrControlTransport
	}
	client := session.Client()
	handshakeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	healthBefore, err := client.HealthContext(handshakeCtx)
	if err != nil {
		cancel()
		return zeroadapter.ConfigurationPublishResult{}, err
	}
	session.RecordHealth(healthBefore, false)
	caps, err := client.CapabilitiesContext(handshakeCtx)
	cancel()
	if err == nil {
		session.RecordCapabilities(caps)
	}
	if err != nil {
		if errors.Is(err, zeroadapter.ErrControlContractIncompatible) {
			return zeroadapter.ConfigurationPublishResult{}, fmt.Errorf("%w：当前内核控制面契约版本过高，暂不兼容", zeroadapter.ErrConfigurationCapabilityUnavailable)
		}
		return zeroadapter.ConfigurationPublishResult{}, err
	}
	if len(caps.Protocols) > 0 {
		info := caps.ToNativeBuildInfo(healthBefore.EngineBuildID)
		if err := zeroadapter.ValidateNativeBuildInfoConfig(info, runtimeConfig); err != nil {
			return zeroadapter.ConfigurationPublishResult{}, err
		}
		if zeroadapter.RequiresDirectInboundUDP(runtimeConfig) && !caps.SupportsDirectInboundUDP() {
			return zeroadapter.ConfigurationPublishResult{}, fmt.Errorf("%w：未确认 direct 入站 UDP 能力，未应用入口 UDP 设置", zeroadapter.ErrConfigurationCapabilityUnavailable)
		}
	}

	validateCtx, validateCancel := context.WithTimeout(ctx, 10*time.Second)
	err = client.ValidateConfigContext(validateCtx, runtimeConfig)
	validateCancel()
	if err != nil {
		var cmdErr *zeroadapter.ControlCommandError
		if errors.As(err, &cmdErr) {
			msg := strings.ToLower(cmdErr.Message)
			for _, fact := range []string{"unknown field", "not compiled", "unsupported config schema"} {
				if strings.Contains(msg, fact) {
					return zeroadapter.ConfigurationPublishResult{Output: cmdErr.Message}, fmt.Errorf("%w：%s", zeroadapter.ErrConfigurationCapabilityUnavailable, cmdErr.Message)
				}
			}
			return zeroadapter.ConfigurationPublishResult{Output: cmdErr.Message}, fmt.Errorf("Zero 配置校验拒绝：%s", cmdErr.Message)
		}
		return zeroadapter.ConfigurationPublishResult{}, err
	}

	activatedAt := time.Now().UTC()
	applyResult, err := client.ApplyConfigContext(ctx, runtimeConfig)
	if err != nil {
		out := strings.TrimSpace("ZBOARD_CONTROL_LINK=ws\n" + applyResult.Message)
		if applyResult.MayHaveApplied {
			return zeroadapter.ConfigurationPublishResult{
				Output:                out,
				ActivatedAt:           activatedAt,
				Committed:             applyResult.Committed,
				MayHaveApplied:        true,
				RetirementUnconfirmed: applyResult.RetirementUnconfirmed,
			}, err
		}
		return zeroadapter.ConfigurationPublishResult{Output: out, ActivatedAt: activatedAt}, err
	}

	// Confirm the running instance after commit; Zero may rotate the reverse
	// link immediately after flushing the `config.apply` response if
	// `api.control.connect` itself changed, so a post-apply transport close
	// does not invalidate the already-acknowledged commit.
	coreID := healthBefore.CoreInstanceID
	postCtx, postCancel := context.WithTimeout(ctx, 5*time.Second)
	if postHealth, postErr := client.HealthContext(postCtx); postErr == nil && postHealth.CoreInstanceID != "" {
		session.RecordHealth(postHealth, false)
		coreID = postHealth.CoreInstanceID
	}
	postCancel()
	if hub != nil {
		hub.MarkApplied(session.nodeID, configSHA, coreID, activatedAt)
	}

	var lines []string
	lines = append(lines, "ZBOARD_CONTROL_LINK=ws")
	if applyResult.RetirementUnconfirmed {
		lines = append(lines, "ZBOARD_CONFIG_RETIREMENT_UNCONFIRMED=1")
	}
	lines = append(lines,
		"ZBOARD_CONFIG_COMMITTED="+configSHA,
		"ZBOARD_CONFIG_APPLIED="+configSHA,
	)
	return zeroadapter.ConfigurationPublishResult{
		Output:                strings.Join(lines, "\n"),
		ActivatedAt:           activatedAt,
		Committed:             true,
		RetirementUnconfirmed: applyResult.RetirementUnconfirmed,
	}, nil
}
