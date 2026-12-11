package plugins

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"time"
)

type Session struct {
	Token        string    `json:"token"`
	BridgeToken  string    `json:"bridge_token"`
	PluginID     string    `json:"plugin_id"`
	PageID       string    `json:"page_id"`
	SlotID       string    `json:"slot_id,omitempty"`
	Slot         string    `json:"slot,omitempty"`
	Surface      string    `json:"surface"`
	Purpose      string    `json:"purpose"`
	Entrypoint   string    `json:"entrypoint"`
	URL          string    `json:"url"`
	Generation   uint64    `json:"generation"`
	ExpiresAt    time.Time `json:"expires_at"`
	UserID       uint      `json:"-"`
	TargetUserID uint      `json:"target_user_id,omitempty"`
}

func randomToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func (m *Manager) invalidate(id string) {
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	for token, s := range m.sessions {
		if s.PluginID == id {
			delete(m.sessions, token)
		}
	}
}
func (m *Manager) CreateSession(id, pageID, surface string, userID uint, admin, configuration bool) (Session, error) {
	if err := m.guard(m.db); err != nil {
		return Session{}, err
	}
	v, err := m.load(id)
	if err != nil {
		return Session{}, err
	}
	if !v.Compatibility.Compatible || v.State == "uninstalled" || !hasCapability(v, PageCapability) || (configuration && !configCanRead(v) && !configCanWrite(v)) {
		return Session{}, ErrUnavailable
	}
	if surface == "admin" && !admin || surface == "account" && userID == 0 {
		return Session{}, errors.New("plugin surface is not authorized")
	}
	purpose := "business"
	if configuration {
		purpose = "configuration"
		if !admin || surface != "admin" {
			return Session{}, errors.New("configuration requires administrator")
		}
	} else if !v.Enabled || v.State != "active" || !hasCapability(v, PageCapability) {
		return Session{}, ErrUnavailable
	}
	found := false
	for _, p := range v.Manifest.Contributions.Pages {
		pp := p.Purpose
		if pp == "" {
			pp = "business"
		}
		if p.ID == pageID && p.Surface == surface && pp == purpose {
			found = true
		}
	}
	if !found {
		return Session{}, errors.New("plugin page not declared")
	}
	if purpose == "business" {
		visible, err := m.menuPageVisible(id, pageID, surface)
		if err != nil {
			return Session{}, ErrUnavailable
		}
		if !visible {
			return Session{}, ErrPermission
		}
	}
	s := Session{Token: randomToken(), BridgeToken: randomToken(), PluginID: id, PageID: pageID, Surface: surface, Purpose: purpose, Entrypoint: v.Manifest.Components.UI[surface], Generation: v.Generation, ExpiresAt: time.Now().Add(10 * time.Minute), UserID: userID}
	s.URL = "/api/v1/plugin-assets/" + s.Token + "/" + s.Entrypoint + "#bridge_token=" + s.BridgeToken
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if m.lost.Load() {
		return Session{}, ErrUnavailable
	}
	if len(m.sessions) >= 2048 {
		return Session{}, errors.New("too many active plugin sessions")
	}
	m.sessions[s.Token] = s
	return s, nil
}

func (m *Manager) CreateSlotSession(id, slotID, slot, surface string, userID uint, admin bool, targetUserID uint) (Session, error) {
	if err := m.guard(m.db); err != nil {
		return Session{}, err
	}
	v, err := m.load(id)
	if err != nil {
		return Session{}, err
	}
	if !v.Compatibility.Compatible || !v.Enabled || v.State != "active" || !slotCapabilityAllowed(v, slot) {
		return Session{}, ErrUnavailable
	}
	if surface == "admin" {
		if !admin || targetUserID == 0 {
			return Session{}, errors.New("plugin slot is not authorized")
		}
	} else if surface == "account" {
		if userID == 0 || targetUserID != userID {
			return Session{}, errors.New("plugin slot is not authorized")
		}
	} else if surface != "public" || targetUserID != 0 {
		return Session{}, errors.New("plugin slot is not authorized")
	}
	var found *Slot
	for i := range v.Manifest.Contributions.Slots {
		candidate := &v.Manifest.Contributions.Slots[i]
		if candidate.ID == slotID && candidate.Slot == slot && candidate.Surface == surface {
			found = candidate
			break
		}
	}
	if found == nil {
		return Session{}, errors.New("plugin slot not declared")
	}
	s := Session{Token: randomToken(), BridgeToken: randomToken(), PluginID: id, SlotID: slotID, Slot: slot, Surface: surface, Purpose: "slot", Entrypoint: found.Entrypoint, Generation: v.Generation, ExpiresAt: time.Now().Add(10 * time.Minute), UserID: userID, TargetUserID: targetUserID}
	s.URL = "/api/v1/plugin-assets/" + s.Token + "/" + s.Entrypoint + "#bridge_token=" + s.BridgeToken
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if m.lost.Load() {
		return Session{}, ErrUnavailable
	}
	if len(m.sessions) >= 2048 {
		return Session{}, errors.New("too many active plugin sessions")
	}
	m.sessions[s.Token] = s
	return s, nil
}
func (m *Manager) CheckSession(token string, userID uint, admin bool) (Session, error) {
	s, err := m.session(token)
	if err != nil {
		return s, err
	}
	if s.UserID != userID || (s.Surface == "admin" && !admin) {
		return Session{}, ErrInvalidSession
	}
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	current, ok := m.sessions[token]
	if !ok || m.lost.Load() || current.Generation != s.Generation {
		return Session{}, ErrInvalidSession
	}
	current.ExpiresAt = time.Now().Add(10 * time.Minute)
	m.sessions[token] = current
	return current, nil
}
func (m *Manager) session(token string) (Session, error) {
	m.sessionMu.RLock()
	s, ok := m.sessions[token]
	m.sessionMu.RUnlock()
	if m.lost.Load() {
		return Session{}, ErrUnavailable
	}
	if !ok || time.Now().After(s.ExpiresAt) {
		return Session{}, ErrInvalidSession
	}
	v, err := m.load(s.PluginID)
	if err != nil {
		return Session{}, fmt.Errorf("%w: session metadata unavailable", ErrUnavailable)
	}
	if s.Generation != v.Generation || !hasCapability(v, PageCapability) || (s.Purpose == "configuration" && !configCanRead(v) && !configCanWrite(v)) || v.State == "uninstalled" || (s.Purpose != "configuration" && (!v.Enabled || v.State != "active")) {
		return Session{}, ErrInvalidSession
	}
	if s.Purpose == "slot" {
		found := false
		for _, c := range v.Manifest.Contributions.Slots {
			found = found || (c.ID == s.SlotID && c.Slot == s.Slot && c.Surface == s.Surface && c.Entrypoint == s.Entrypoint)
		}
		if !found || !slotCapabilityAllowed(v, s.Slot) {
			return Session{}, ErrInvalidSession
		}
	}
	if s.Purpose == "business" {
		visible, err := m.menuPageVisible(s.PluginID, s.PageID, s.Surface)
		if err != nil {
			return Session{}, ErrUnavailable
		}
		if !visible {
			return Session{}, ErrInvalidSession
		}
	}
	return s, nil
}
func (m *Manager) Asset(token, filename string) ([]byte, error) {
	s, err := m.session(token)
	if err != nil {
		return nil, err
	}
	if !SafePath(filename) || path.Ext(filename) == ".map" || len(filename) < 3 || filename[:3] != "ui/" {
		return nil, errors.New("invalid asset")
	}
	v, err := m.load(s.PluginID)
	if err != nil {
		return nil, err
	}
	p, err := m.packageFor(v)
	if err != nil {
		return nil, err
	}
	data, ok := p.Files[filename]
	if !ok {
		return nil, errors.New("asset not declared")
	}
	return data, nil
}

type CatalogPage struct {
	PluginID   string `json:"plugin_id"`
	Page       Page   `json:"page"`
	Generation uint64 `json:"generation"`
}

type CatalogSlot struct {
	PluginID   string `json:"plugin_id"`
	Slot       Slot   `json:"slot"`
	Generation uint64 `json:"generation"`
}

func (m *Manager) Slots(surface, name string, userID uint, admin bool) ([]CatalogSlot, error) {
	if requiredSurface, ok := slotSurfaces[name]; !ok || requiredSurface != surface {
		return nil, errors.New("unknown plugin slot")
	}
	if surface == "admin" && !admin || surface == "account" && userID == 0 {
		return nil, errors.New("surface not authorized")
	}
	rows, err := m.List()
	if err != nil {
		return nil, err
	}
	out := []CatalogSlot{}
	if m.lost.Load() {
		return out, nil
	}
	for _, v := range rows {
		if !v.Enabled || v.State != "active" || !slotCapabilityAllowed(v, name) {
			continue
		}
		for _, contribution := range v.Manifest.Contributions.Slots {
			if contribution.Surface == surface && contribution.Slot == name {
				out = append(out, CatalogSlot{PluginID: v.ID, Slot: contribution, Generation: v.Generation})
			}
		}
	}
	return out, nil
}

func slotCapabilityAllowed(v Installation, name string) bool {
	if !hasCapability(v, PageCapability) {
		return false
	}
	if identitySlots[name] {
		return hasCapability(v, IdentityCapability)
	}
	if paymentSlot(name) {
		return v.Manifest.Components.Server != nil && hasCapability(v, UISlotCapability) && hasCapability(v, CommerceOrdersReadCapability) && hasCapability(v, CommercePaymentsWriteCapability)
	}
	return hasCapability(v, UISlotCapability)
}

func (m *Manager) Pages(surface string, userID uint, admin bool) ([]CatalogPage, error) {
	if surface != "public" && surface != "account" && surface != "admin" {
		return nil, errors.New("unknown surface")
	}
	if surface == "admin" && !admin || surface == "account" && userID == 0 {
		return nil, errors.New("surface not authorized")
	}
	rows, err := m.List()
	if err != nil {
		return nil, err
	}
	out := []CatalogPage{}
	if m.lost.Load() {
		return out, nil
	}
	for _, v := range rows {
		if !v.Enabled || v.State != "active" || !hasCapability(v, PageCapability) {
			continue
		}
		for _, p := range v.Manifest.Contributions.Pages {
			if p.Surface == surface && p.Purpose != "configuration" {
				out = append(out, CatalogPage{PluginID: v.ID, Page: p, Generation: v.Generation})
			}
		}
	}
	return out, nil
}

func (m *Manager) RevokeSession(token string, userID uint) {
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if s, ok := m.sessions[token]; ok && s.UserID == userID {
		delete(m.sessions, token)
	}
}

// Called while holding the lifecycle mutex, immediately before a mutation.
func (m *Manager) configurationSession(token string, userID uint, admin bool) (Session, error) {
	s, err := m.session(token)
	if err != nil {
		return Session{}, err
	}
	if !admin || s.UserID != userID || s.Purpose != "configuration" || s.Surface != "admin" {
		return Session{}, ErrUnavailable
	}
	return s, nil
}
