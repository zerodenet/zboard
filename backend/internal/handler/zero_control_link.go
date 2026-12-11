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
	BinarySHA256 string
	Supported    bool
}

type zeroControlLinkStatus struct {
	Online         bool
	ConnectedAt    *time.Time
	CoreInstanceID string
	Version        string
}

type zeroControlLinkHub struct {
	mu           sync.RWMutex
	sessions     map[uint]*zeroControlLinkSession
	applied      map[uint]zeroControlLinkApplied
	capabilities map[uint]zeroControlLinkCapability
}

func newZeroControlLinkHub() *zeroControlLinkHub {
	return &zeroControlLinkHub{
		sessions:     make(map[uint]*zeroControlLinkSession),
		applied:      make(map[uint]zeroControlLinkApplied),
		capabilities: make(map[uint]zeroControlLinkCapability),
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
	connectedAt := session.connectedAt
	return zeroControlLinkStatus{
		Online:         true,
		ConnectedAt:    &connectedAt,
		CoreInstanceID: session.coreInstanceID,
		Version:        session.kernelVersion,
	}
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

func (hub *zeroControlLinkHub) SetCapability(nodeID uint, binarySHA string, supported bool) {
	if nodeID == 0 || binarySHA == "" {
		return
	}
	hub.mu.Lock()
	hub.capabilities[nodeID] = zeroControlLinkCapability{BinarySHA256: strings.ToLower(binarySHA), Supported: supported}
	hub.mu.Unlock()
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

type zeroControlLinkSession struct {
	nodeID         uint
	assetTag       string
	sourceID       string
	apiID          string
	kernelVersion  string
	coreInstanceID string
	connectedAt    time.Time
	lastSeenUnixMS atomic.Int64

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

func (s *zeroControlLinkSession) runReadLoop(onActivity func(time.Time)) {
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
				onActivity(now)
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
		if json.Unmarshal(data, &header) != nil || header.ID == nil {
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

	touchDB := func(at time.Time) {
		go func() {
			touchCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			updates := map[string]any{
				"connector_last_seen_at": at,
				"last_seen_at":           at,
				"is_online":              true,
			}
			if kernelVersion != "" {
				updates["version"] = strings.TrimPrefix(kernelVersion, "v")
			}
			_ = h.db.WithContext(touchCtx).Model(&model.Node{}).Where("id = ?", eventNode.ID).Updates(updates).Error
		}()
	}
	touchDB(session.connectedAt)

	session.runReadLoop(touchDB)
}

func (h *handlers) controlLinkForPublication(node model.Node, probe kernelProbe) bool {
	hub := h.controlLinkHub()
	if probe.ControlLinkKnown {
		if probe.BinarySHA256 != "" {
			hub.SetCapability(node.ID, probe.BinarySHA256, probe.ControlLink)
		}
		return probe.ControlLink
	}
	if hub.Get(node.ID) != nil {
		if probe.BinarySHA256 != "" {
			hub.SetCapability(node.ID, probe.BinarySHA256, true)
		}
		return true
	}
	if probe.BinarySHA256 != "" {
		if supported, known := hub.Capability(node.ID, probe.BinarySHA256); known {
			return supported
		}
	}
	return false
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
	caps, err := client.CapabilitiesContext(handshakeCtx)
	cancel()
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
