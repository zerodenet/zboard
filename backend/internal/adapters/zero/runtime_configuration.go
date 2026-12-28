package zero

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
)

type RuntimeConfigurationRenderRequest struct {
	NodeID uint
	APIKey string
	// Explicit wire contract; never inferred from a product version. Empty uses zero.event.v1.
	ConnectorContract     string
	SuppressMieruFallback bool
	DeviceLoad            bool
	ControlLink           bool
	// ControlLinkOptions optionally overrides api.control.connect tuning fields
	// (`connect_timeout_ms`, `announce_health_on_connect`, `auto_subscribe_events`).
	// When nil, options are loaded from Snapshot.NodeConfig["control_link"] if set.
	ControlLinkOptions *ControlLinkConnectOptions
	// SuppressControlLinkExtended omits the newer api.control.connect fields
	// when a binary probe explicitly confirmed they are unsupported.
	SuppressControlLinkExtended bool
	// SuppressControlLinkDetour omits api.control.connect.detour when a binary
	// probe explicitly confirmed the installed kernel does not support it.
	SuppressControlLinkDetour bool
	// SuppressTCPHalfCloseProbeTarget omits runtime.tcp_half_close_probe_target
	// when a live capability probe explicitly confirmed the installed kernel does
	// not advertise diagnostic_tcp_half_close_v1.
	SuppressTCPHalfCloseProbeTarget bool
	Now                             time.Time
	Snapshot                        network.RuntimeConfigurationSnapshot
}

type RuntimeConfigurationRenderer struct {
	Cipher Cipher
}

func (r RuntimeConfigurationRenderer) Render(request RuntimeConfigurationRenderRequest) ([]byte, string, error) {
	return r.render(request, nil)
}

func (r RuntimeConfigurationRenderer) render(request RuntimeConfigurationRenderRequest, endpointTargets map[uint]uint64) ([]byte, string, error) {
	if r.Cipher == nil || request.NodeID == 0 || request.Now.IsZero() {
		return nil, "", errors.New("Zero runtime configuration renderer is unavailable")
	}
	panelURL := strings.TrimRight(strings.TrimSpace(request.Snapshot.SiteURL), "/")
	parsedURL, err := url.Parse(panelURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return nil, "", errors.New("site_url must be an absolute HTTP(S) URL reachable by the VPS before installing Zero")
	}
	if request.APIKey == "" {
		return nil, "", errors.New("Zero connector credential is unavailable")
	}
	now := request.Now.UTC()
	nodeZeroCfg, err := ParseAndValidateNodeZeroConfig(request.Snapshot.NodeConfig)
	if err != nil {
		return nil, "", fmt.Errorf("invalid node Zero configuration: %w", err)
	}
	controlLinkOpts := request.ControlLinkOptions
	if controlLinkOpts == nil {
		controlLinkOpts = nodeZeroCfg.ControlLink
	}
	if err := ValidateControlLinkConnectOptions(controlLinkOpts); err != nil {
		return nil, "", fmt.Errorf("invalid node control_link configuration: %w", err)
	}
	if request.SuppressControlLinkExtended {
		controlLinkOpts = nil
	}
	inbounds := make([]map[string]interface{}, 0, len(request.Snapshot.Endpoints))
	routeCfg := map[string]interface{}{"rules": make([]interface{}, 0), "final": map[string]interface{}{"type": "direct"}}
	if nodeZeroCfg.RoutePolicy != nil {
		if nodeZeroCfg.RoutePolicy.ASNDatabase != "" {
			routeCfg["asn_database"] = nodeZeroCfg.RoutePolicy.ASNDatabase
		}
		if len(nodeZeroCfg.RoutePolicy.Rules) > 0 {
			policyRules := make([]interface{}, 0, len(nodeZeroCfg.RoutePolicy.Rules))
			for _, rule := range nodeZeroCfg.RoutePolicy.Rules {
				policyRules = append(policyRules, map[string]interface{}{
					"condition": runtimeCondition(rule.Condition),
					"action":    runtimeAction(rule.Action),
				})
			}
			routeCfg["rules"] = policyRules
		}
	}
	config := map[string]interface{}{
		"inbounds":  inbounds,
		"outbounds": make([]interface{}, 0),
		"mode":      map[string]interface{}{"type": "rule"},
		"route":     routeCfg,
	}
	runtimeCfg := map[string]any{}
	if nodeZeroCfg.RoutePolicy != nil && len(nodeZeroCfg.RoutePolicy.DNSServers) > 0 {
		dispatch := make([]interface{}, 0, len(nodeZeroCfg.RoutePolicy.DNSDispatch))
		for _, item := range nodeZeroCfg.RoutePolicy.DNSDispatch {
			dispatch = append(dispatch, map[string]interface{}{
				"condition": runtimeCondition(item.Condition),
				"server":    item.Server,
			})
		}
		runtimeCfg["dns"] = map[string]any{
			"servers": nodeZeroCfg.RoutePolicy.DNSServers, "default_server": nodeZeroCfg.RoutePolicy.DNSDefaultServer, "dispatch": dispatch,
		}
	}
	if !request.SuppressTCPHalfCloseProbeTarget && nodeZeroCfg.Runtime != nil {
		if probeTarget := strings.TrimSpace(nodeZeroCfg.Runtime.TCPHalfCloseProbeTarget); probeTarget != "" {
			runtimeCfg["tcp_half_close_probe_target"] = probeTarget
		}
	}
	if len(runtimeCfg) > 0 {
		config["runtime"] = runtimeCfg
	}
	loadedPools := map[uint]*loadedPoolGraph{}
	for _, endpoint := range request.Snapshot.Endpoints {
		if !supportedRuntimeProtocol(endpoint.Protocol) {
			return nil, "", fmt.Errorf("protocol endpoint %d cannot be published: 面板无法识别该协议。", endpoint.ID)
		}
		rawConfig, err := r.Cipher.Decrypt(endpoint.ServerConfig)
		if err != nil {
			return nil, "", fmt.Errorf("decrypt protocol endpoint %d config: %w", endpoint.ID, err)
		}
		var protocol map[string]interface{}
		if err := json.Unmarshal([]byte(rawConfig), &protocol); err != nil {
			return nil, "", fmt.Errorf("protocol endpoint %d config is invalid JSON: %w", endpoint.ID, err)
		}
		if kind, _ := protocol["type"].(string); !strings.EqualFold(strings.TrimSpace(kind), endpoint.Protocol) {
			return nil, "", fmt.Errorf("protocol endpoint %d config type must be %s", endpoint.ID, endpoint.Protocol)
		}
		if endpoint.Certificate != nil {
			if err := applyRuntimeCertificate(protocol, endpoint.Protocol, *endpoint.Certificate, now); err != nil {
				return nil, "", fmt.Errorf("protocol endpoint %d managed certificate: %w", endpoint.ID, err)
			}
		}
		if endpoint.Port <= 0 || endpoint.Port > 65535 {
			return nil, "", fmt.Errorf("protocol endpoint %d listen port is invalid", endpoint.ID)
		}
		endpointInbounds, err := r.renderEndpoint(endpoint, protocol, request.SuppressMieruFallback)
		if err != nil {
			return nil, "", fmt.Errorf("compile protocol endpoint %d: %w", endpoint.ID, err)
		}
		inbounds = append(inbounds, endpointInbounds...)
		if endpointTargets != nil && endpoint.DeliveryRevision != 0 && len(endpointInbounds) > 0 {
			endpointTargets[endpoint.ID] = endpoint.DeliveryRevision
		}
		if len(endpointInbounds) > 0 && endpoint.EgressProxyPoolID != nil {
			poolState, err := r.loadOrAppendPoolGraph(config, loadedPools, endpoint.EgressProxyPool)
			if err != nil {
				return nil, "", fmt.Errorf("protocol endpoint %d egress proxy pool: %w", endpoint.ID, err)
			}
			ownerTag := fmt.Sprintf("endpoint-%d", endpoint.ID)
			target, err := poolState.resolveSelector(config, ownerTag, endpoint.EgressPoolSelector, false)
			if err != nil {
				return nil, "", fmt.Errorf("protocol endpoint %d egress proxy pool selector: %w", endpoint.ID, err)
			}
			appendInboundRoute(config, ownerTag, map[string]interface{}{"type": "route", "outbound": target})
		} else if len(endpointInbounds) > 0 && strings.TrimSpace(endpoint.EgressConfig) != "" {
			rawEgress, err := r.Cipher.Decrypt(endpoint.EgressConfig)
			if err != nil {
				return nil, "", fmt.Errorf("decrypt protocol endpoint %d egress config: %w", endpoint.ID, err)
			}
			_, canonical, err := network.NormalizeProtocolEndpointEgressConfig(rawEgress)
			if err != nil {
				return nil, "", fmt.Errorf("protocol endpoint %d egress config is invalid: %w", endpoint.ID, err)
			}
			if canonical == "" {
				return nil, "", fmt.Errorf("protocol endpoint %d egress config must contain a proxy outbound", endpoint.ID)
			}
			var egressProtocol map[string]interface{}
			if err := json.Unmarshal([]byte(canonical), &egressProtocol); err != nil {
				return nil, "", fmt.Errorf("protocol endpoint %d egress config is invalid JSON: %w", endpoint.ID, err)
			}
			tag := fmt.Sprintf("endpoint-%d-egress", endpoint.ID)
			outbound := map[string]interface{}{"tag": tag, "protocol": egressProtocol}
			if dial, exists := egressProtocol["dial"]; exists {
				delete(egressProtocol, "dial")
				outbound["dial"] = dial
			}
			config["outbounds"] = append(config["outbounds"].([]interface{}), outbound)
			appendInboundRoute(config, fmt.Sprintf("endpoint-%d", endpoint.ID), map[string]interface{}{"type": "route", "outbound": tag})
		}
	}

	config["inbounds"] = inbounds
	if err := r.appendNetworkEntries(config, request.Snapshot.NetworkEntries, loadedPools); err != nil {
		return nil, "", err
	}
	inbounds = config["inbounds"].([]map[string]interface{})
	ports := make(map[int]bool, len(inbounds))
	for _, inbound := range inbounds {
		listen, _ := inbound["listen"].(map[string]interface{})
		if port, ok := listen["port"].(int); ok {
			ports[port] = true
		}
	}
	for _, forward := range request.Snapshot.PortForwards {
		if ports[forward.Port] {
			return nil, "", fmt.Errorf("端口转发 %d 的监听端口 %d 已占用", forward.ID, forward.Port)
		}
		ports[forward.Port] = true
		inbounds = append(inbounds, map[string]interface{}{
			"tag":      network.PortForwardTag(forward.ID),
			"listen":   map[string]interface{}{"address": forward.ListenAddress, "port": forward.Port},
			"udp":      map[string]interface{}{"enabled": true},
			"protocol": map[string]interface{}{"type": "direct", "target": forward.TargetAddress, "port": forward.TargetPort},
		})
	}
	if len(inbounds) == 0 {
		inbounds = append(inbounds, BootstrapControlInbound())
	}
	config["inbounds"] = inbounds

	// Resolve management control-link detour independently from business routes
	// so referenced proxy pools are loaded even when no business entry uses them.
	resolvedControlDetour := ""
	if request.ControlLink && controlLinkOpts != nil && !request.SuppressControlLinkDetour && controlLinkOpts.EffectiveDetourPolicy() == ControlLinkDetourPolicyFixedProxy {
		if controlLinkOpts.DetourProxyPoolID != nil && *controlLinkOpts.DetourProxyPoolID > 0 {
			if request.Snapshot.ControlLinkProxyPool == nil || request.Snapshot.ControlLinkProxyPool.ID != *controlLinkOpts.DetourProxyPoolID {
				return nil, "", fmt.Errorf("管理连接引用的代理池 #%d 不存在或未加载", *controlLinkOpts.DetourProxyPoolID)
			}
			poolState, err := r.loadOrAppendPoolGraph(config, loadedPools, request.Snapshot.ControlLinkProxyPool)
			if err != nil {
				return nil, "", fmt.Errorf("加载管理连接代理池 #%d 失败: %w", *controlLinkOpts.DetourProxyPoolID, err)
			}
			target, err := poolState.resolveSelector(config, "control-link", controlLinkOpts.DetourProxyPoolSelector, false)
			if err != nil {
				return nil, "", fmt.Errorf("解析管理连接代理池选路失败: %w", err)
			}
			resolvedControlDetour = target
		} else if strings.TrimSpace(controlLinkOpts.Detour) != "" {
			resolvedControlDetour = strings.TrimSpace(controlLinkOpts.Detour)
		}
		if resolvedControlDetour != "" {
			if err := validateControlLinkDetourTarget(resolvedControlDetour, inbounds, config); err != nil {
				return nil, "", err
			}
		}
	}

	if err := validatePolicyReferences(nodeZeroCfg.RoutePolicy, inbounds, config); err != nil {
		return nil, "", err
	}
	if request.ConnectorContract == "" || request.ConnectorContract == "zero.event.v1" || request.ConnectorContract == "zero.event.v2" {
		config["api"] = connectorAPIConfig(panelURL, request.NodeID, request.APIKey, parsedURL.Scheme == "http", request.DeviceLoad, request.ControlLink, controlLinkOpts, resolvedControlDetour)
	} else if request.ConnectorContract == "legacy.push" {
		config["api"] = LegacyEventAPIConfig(panelURL, request.NodeID, parsedURL.Scheme == "http")
		config["push"] = map[string]interface{}{
			"url": panelURL, "node_id": strconv.FormatUint(uint64(request.NodeID), 10),
			"api_key_env": "ZERO_PANEL_API_KEY", "heartbeat_interval_seconds": 30,
			"pull_commands": true, "command_poll_interval_seconds": 10,
		}
	}
	if request.ConnectorContract != "" && request.ConnectorContract != "zero.event.v1" && request.ConnectorContract != "zero.event.v2" && request.ConnectorContract != "legacy.push" {
		return nil, "", errors.New("unknown Connector wire contract")
	}
	payload, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return nil, "", err
	}
	payload = append(payload, '\n')
	digest := sha256.Sum256(payload)
	return payload, hex.EncodeToString(digest[:]), nil
}

func supportedRuntimeProtocol(protocol string) bool {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "vmess", "vless", "trojan", "shadowsocks", "hysteria2", "mieru", "anytls", "tuic":
		return true
	default:
		return false
	}
}

func applyRuntimeCertificate(protocol map[string]interface{}, protocolType string, certificate network.RuntimeConfigurationCertificate, now time.Time) error {
	if certificate.NotAfter == nil || !certificate.NotAfter.After(now) {
		return errors.New("certificate is expired")
	}
	if certificate.Status != "active" && certificate.Status != "failed" {
		return fmt.Errorf("certificate status is %s", certificate.Status)
	}
	if strings.TrimSpace(certificate.CertPath) == "" || strings.TrimSpace(certificate.KeyPath) == "" {
		return errors.New("certificate file paths are unavailable")
	}
	switch strings.ToLower(strings.TrimSpace(protocolType)) {
	case "vless":
		tls, ok := protocol["tls"].(map[string]interface{})
		if !ok || tls == nil {
			return errors.New("VLESS endpoint is not configured for TLS")
		}
		tls["cert_path"], tls["key_path"] = certificate.CertPath, certificate.KeyPath
	case "vmess", "trojan", "anytls":
		tls, _ := protocol["tls"].(map[string]interface{})
		if tls == nil {
			tls = make(map[string]interface{})
			protocol["tls"] = tls
		}
		tls["cert_path"], tls["key_path"] = certificate.CertPath, certificate.KeyPath
	case "hysteria2", "tuic":
		protocol["cert_path"], protocol["key_path"] = certificate.CertPath, certificate.KeyPath
	default:
		return fmt.Errorf("%s does not support managed certificates", protocolType)
	}
	return nil
}

func (r RuntimeConfigurationRenderer) renderEndpoint(endpoint network.RuntimeConfigurationEndpoint, protocol map[string]interface{}, suppressMieruFallback bool) ([]map[string]interface{}, error) {
	listenAddress, err := network.NormalizeProtocolListenAddress(endpoint.ListenAddress)
	if err != nil {
		return nil, err
	}
	// Both bare and bracketed literals are accepted by the v0.0.3 kernel.
	// Preserve existing emitted endpoint spelling for unchanged listeners.
	if strings.Contains(listenAddress, ":") {
		listenAddress = "[" + listenAddress + "]"
	}
	endpoint.Credentials = append([]network.RuntimeConfigurationCredential(nil), endpoint.Credentials...)
	tuicPasswords := make(map[uint]string)
	for i := range endpoint.Credentials {
		c := &endpoint.Credentials[i]
		if c.MaterialVersion == 0 {
			continue
		}
		if c.MaterialVersion != entitlements.CredentialMaterialVersion {
			return nil, entitlements.ErrCredentialMaterial
		}
		seed, e := r.Cipher.Decrypt(c.Secret)
		if e != nil {
			return nil, e
		}
		c.PrincipalKey, e = entitlements.CredentialBindingPrincipal(seed, entitlements.CredentialBinding{CredentialID: c.ID, NodeID: endpoint.NodeID, EndpointID: endpoint.ID})
		if e != nil {
			return nil, e
		}
		method, _ := protocol["cipher"].(string)
		secret, e := entitlements.RenderCredentialMaterial(seed, endpoint.Protocol, method)
		if e != nil {
			return nil, e
		}
		if strings.EqualFold(strings.TrimSpace(endpoint.Protocol), "tuic") {
			pass, passErr := entitlements.RenderCredentialMaterial(seed, "tuic-password", "")
			if passErr != nil {
				return nil, passErr
			}
			tuicPasswords[c.ID] = pass
		}
		c.Secret, e = r.Cipher.Encrypt(secret)
		if e != nil {
			return nil, e
		}
		c.MaterialVersion = 0
	}
	credentials := endpoint.Credentials
	if endpoint.ActiveSubscriptionCount > 0 && len(credentials) == 0 {
		return nil, fmt.Errorf("protocol endpoint %d has %d active subscriptions but no active credentials after reconciliation", endpoint.ID, endpoint.ActiveSubscriptionCount)
	}
	kind := strings.ToLower(strings.TrimSpace(endpoint.Protocol))
	switch kind {
	case "shadowsocks":
		if err := r.configureShadowsocks(protocol, credentials); err != nil {
			return nil, err
		}
		return []map[string]interface{}{runtimeInbound(listenAddress, endpoint.Port, fmt.Sprintf("endpoint-%d", endpoint.ID), protocol)}, nil
	case "vless", "vmess":
		users := make([]interface{}, 0, len(credentials))
		defaultCipher, defaultFlow := "aes-128-gcm", ""
		if configured, ok := protocol["users"].([]interface{}); ok && len(configured) > 0 {
			if first, ok := configured[0].(map[string]interface{}); ok {
				if value, ok := first["cipher"].(string); ok && strings.TrimSpace(value) != "" {
					defaultCipher = value
				}
				if value, ok := first["flow"].(string); ok {
					defaultFlow = strings.TrimSpace(value)
				}
			}
		}
		for _, credential := range credentials {
			secret, err := r.decryptCredential(credential)
			if err != nil {
				return nil, err
			}
			user, err := managedAccessUserFields(credential)
			if err != nil {
				return nil, err
			}
			user["id"] = secret
			if kind == "vmess" {
				user["cipher"] = defaultCipher
			} else if defaultFlow != "" {
				user["flow"] = defaultFlow
			}
			users = append(users, user)
		}
		protocol["users"] = users
		return []map[string]interface{}{runtimeInbound(listenAddress, endpoint.Port, fmt.Sprintf("endpoint-%d", endpoint.ID), protocol)}, nil
	case "trojan", "hysteria2", "anytls":
		users := make([]interface{}, 0, len(credentials))
		for _, credential := range credentials {
			secret, err := r.decryptCredential(credential)
			if err != nil {
				return nil, err
			}
			user, err := managedAccessUserFields(credential)
			if err != nil {
				return nil, err
			}
			user["password"] = secret
			users = append(users, user)
		}
		if (kind == "hysteria2" || kind == "anytls") && len(users) == 0 {
			return []map[string]interface{}{}, nil
		}
		delete(protocol, "password")
		protocol["users"] = users
		return []map[string]interface{}{runtimeInbound(listenAddress, endpoint.Port, fmt.Sprintf("endpoint-%d", endpoint.ID), protocol)}, nil
	case "tuic":
		users := make([]interface{}, 0, len(credentials))
		for _, credential := range credentials {
			secret, err := r.decryptCredential(credential)
			if err != nil {
				return nil, err
			}
			user, err := managedAccessUserFields(credential)
			if err != nil {
				return nil, err
			}
			password := tuicPasswords[credential.ID]
			if password == "" {
				password = secret
			}
			user["uuid"] = secret
			user["password"] = password
			users = append(users, user)
		}
		if len(users) == 0 {
			return []map[string]interface{}{}, nil
		}
		delete(protocol, "uuid")
		delete(protocol, "password")
		protocol["users"] = users
		return []map[string]interface{}{runtimeInbound(listenAddress, endpoint.Port, fmt.Sprintf("endpoint-%d", endpoint.ID), protocol)}, nil
	case "mieru":
		users := make([]interface{}, 0, len(credentials)+1)
		for _, credential := range credentials {
			secret, err := r.decryptCredential(credential)
			if err != nil {
				return nil, err
			}
			principalKey := strings.TrimSpace(credential.PrincipalKey)
			if principalKey == "" {
				return nil, fmt.Errorf("protocol credential %d has no principal_key", credential.ID)
			}
			users = append(users, map[string]interface{}{"principal_key": principalKey, "username": secret, "password": secret})
		}
		if !endpoint.MieruPrincipalReady && !suppressMieruFallback {
			password := mieruEndpointPassword(protocol)
			if password == "" {
				return nil, fmt.Errorf("Mieru endpoint %d fallback credential is unavailable", endpoint.ID)
			}
			users = append(users, map[string]interface{}{"username": password, "password": password, "principal_key": fmt.Sprintf("migration:endpoint:%d", endpoint.ID)})
		}
		if len(users) == 0 {
			return []map[string]interface{}{}, nil
		}
		protocol["users"] = users
		return []map[string]interface{}{runtimeInbound(listenAddress, endpoint.Port, fmt.Sprintf("endpoint-%d", endpoint.ID), protocol)}, nil
	default:
		return []map[string]interface{}{runtimeInbound(listenAddress, endpoint.Port, fmt.Sprintf("endpoint-%d", endpoint.ID), protocol)}, nil
	}
}

func (r RuntimeConfigurationRenderer) decryptCredential(credential network.RuntimeConfigurationCredential) (string, error) {
	secret, err := r.Cipher.Decrypt(credential.Secret)
	if err != nil {
		return "", fmt.Errorf("decrypt protocol credential %d: %w", credential.ID, err)
	}
	return secret, nil
}

func managedAccessUserFields(credential network.RuntimeConfigurationCredential) (map[string]interface{}, error) {
	policyRevision := credential.PolicyRevision
	if policyRevision == 0 {
		return nil, fmt.Errorf("subscription %d kernel policy has not been prepared", credential.SubscriptionID)
	}
	user := map[string]interface{}{"principal_key": credential.PrincipalKey, "policy_revision": policyRevision}
	if credential.SoleActiveCredential && credential.SpeedLimitMbps > 0 {
		speedMbps := uint64(credential.SpeedLimitMbps)
		if speedMbps > math.MaxUint64/125_000 {
			return nil, fmt.Errorf("subscription %d speed limit exceeds the Zero policy range", credential.SubscriptionID)
		}
		user["up_bps"], user["down_bps"] = speedMbps*125_000, speedMbps*125_000
	}
	if credential.SoleActiveCredential && credential.DeviceLimit > 0 {
		if uint64(credential.DeviceLimit) > math.MaxUint32 {
			return nil, fmt.Errorf("subscription %d device limit exceeds the Zero policy range", credential.SubscriptionID)
		}
		user["device_limit"] = uint32(credential.DeviceLimit)
	}
	return user, nil
}

func (r RuntimeConfigurationRenderer) configureShadowsocks(protocol map[string]interface{}, credentials []network.RuntimeConfigurationCredential) error {
	cipherName, _ := protocol["cipher"].(string)
	if strings.EqualFold(strings.TrimSpace(cipherName), "2022-blake3-chacha20-poly1305") && len(credentials) > 1 {
		return fmt.Errorf("Shadowsocks cipher %s cannot identify multiple managed users on one endpoint port; use a legacy AEAD cipher or a 2022 AES cipher", strings.TrimSpace(cipherName))
	}
	users := make([]interface{}, 0, len(credentials))
	for _, credential := range credentials {
		secret, err := r.decryptCredential(credential)
		if err != nil {
			return err
		}
		user, err := managedAccessUserFields(credential)
		if err != nil {
			return err
		}
		user["password"] = secret
		users = append(users, user)
	}
	if shadowsocksUsesIdentity(cipherName) {
		identity, _ := protocol["password"].(string)
		identity = strings.TrimSpace(identity)
		if identity == "" {
			return fmt.Errorf("Shadowsocks cipher %s requires a stable endpoint identity password", strings.TrimSpace(cipherName))
		}
		for _, rawUser := range users {
			user, _ := rawUser.(map[string]interface{})
			if password, _ := user["password"].(string); password == identity {
				return errors.New("managed Shadowsocks user reuses the endpoint identity password")
			}
		}
		protocol["identity_password"] = identity
	} else {
		delete(protocol, "identity_password")
	}
	delete(protocol, "password")
	protocol["users"] = users
	return nil
}

func shadowsocksUsesIdentity(cipher string) bool {
	switch strings.ToLower(strings.TrimSpace(cipher)) {
	case "2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm":
		return true
	default:
		return false
	}
}

func mieruEndpointPassword(protocol map[string]interface{}) string {
	users, _ := protocol["users"].([]interface{})
	if len(users) == 0 {
		return ""
	}
	user, _ := users[0].(map[string]interface{})
	password, _ := user["password"].(string)
	return strings.TrimSpace(password)
}

func runtimeInbound(address string, port int, tag string, protocol map[string]interface{}) map[string]interface{} {
	inbound := map[string]interface{}{"tag": tag, "listen": map[string]interface{}{"address": address, "port": port}, "protocol": protocol}
	if sniff, ok := protocol["sniff"].(bool); ok {
		delete(protocol, "sniff")
		if sniff {
			inbound["sniff"] = true
			if override, ok := protocol["sniff_override_destination"].(bool); ok && !override {
				inbound["sniff_override_destination"] = false
			}
		}
	}
	delete(protocol, "sniff_override_destination")
	return inbound
}

func BootstrapControlInbound() map[string]interface{} {
	return map[string]interface{}{
		"tag": "zboard-control-bootstrap", "listen": map[string]interface{}{"address": "127.0.0.1", "port": 0},
		"protocol": map[string]interface{}{"type": "direct"},
	}
}

type runtimeNetworkPath struct {
	Outbounds []map[string]interface{} `json:"outbounds"`
	Groups    []map[string]interface{} `json:"outbound_groups"`
	Target    string                   `json:"target"`
}

func networkEntryTag(id uint) string { return fmt.Sprintf("entry-%d", id) }

func appendInboundRoute(config map[string]interface{}, inboundTag string, action map[string]interface{}) {
	route := config["route"].(map[string]interface{})
	rules, _ := route["rules"].([]interface{})
	route["rules"] = append(rules, map[string]interface{}{"condition": map[string]interface{}{"type": "inbound", "values": []string{inboundTag}}, "action": action})
}

func appendEntryRoute(config map[string]interface{}, entryID uint, action map[string]interface{}) {
	appendInboundRoute(config, networkEntryTag(entryID), action)
}

func (path runtimeNetworkPath) appendTo(config map[string]interface{}, entryID uint, networkKind string) error {
	if networkKind != "tcp" {
		if err := path.validateDatagram(); err != nil {
			return err
		}
	}
	target, err := path.appendGraph(config, networkEntryTag(entryID)+"/")
	if err != nil {
		return err
	}
	appendEntryRoute(config, entryID, map[string]interface{}{"type": "route", "outbound": target})
	return nil
}

func (path runtimeNetworkPath) appendGraph(config map[string]interface{}, prefix string) (string, error) {
	names := map[string]string{}
	for _, list := range [][]map[string]interface{}{path.Outbounds, path.Groups} {
		for _, item := range list {
			tag, _ := item["tag"].(string)
			if tag == "" || names[tag] != "" {
				return "", errors.New("代理路径的 tag 必须非空且唯一")
			}
			names[tag] = prefix + tag
		}
	}
	if names[path.Target] == "" {
		return "", errors.New("请选择代理路径中存在的 target")
	}
	outbounds, _ := config["outbounds"].([]interface{})
	if outbounds == nil {
		outbounds = []interface{}{}
	}
	for _, item := range path.Outbounds {
		item["tag"] = names[item["tag"].(string)]
		outbounds = append(outbounds, item)
	}
	config["outbounds"] = outbounds
	groups, _ := config["outbound_groups"].([]interface{})
	if groups == nil {
		groups = []interface{}{}
	}
	for _, item := range path.Groups {
		item["tag"] = names[item["tag"].(string)]
		memberKey := "outbounds"
		if item["type"] == "relay" {
			memberKey = "proxies"
		}
		members, ok := item[memberKey].([]interface{})
		if !ok || len(members) == 0 {
			return "", errors.New("代理组必须包含 outbounds")
		}
		for index, value := range members {
			name, _ := value.(string)
			if names[name] == "" {
				return "", errors.New("代理组引用了不存在的出口")
			}
			members[index] = names[name]
		}
		for _, key := range []string{"selected", "default"} {
			if value, exists := item[key]; exists {
				name, _ := value.(string)
				if names[name] == "" {
					return "", errors.New("代理组选择了不存在的出口")
				}
				item[key] = names[name]
			}
		}
		groups = append(groups, item)
	}
	config["outbound_groups"] = groups
	return names[path.Target], nil
}

func (path runtimeNetworkPath) validateDatagram() error {
	return path.validateDatagramFrom(path.Target)
}

func (path runtimeNetworkPath) validateDatagramFrom(startTag string) error {
	nodes := map[string]map[string]interface{}{}
	for _, list := range [][]map[string]interface{}{path.Outbounds, path.Groups} {
		for _, item := range list {
			tag, _ := item["tag"].(string)
			nodes[tag] = item
		}
	}
	visited := map[string]bool{}
	var visit func(string, bool) error
	visit = func(tag string, finalHop bool) error {
		key := fmt.Sprintf("%s/%t", tag, finalHop)
		if visited[key] {
			return nil
		}
		visited[key] = true
		item := nodes[tag]
		if item == nil {
			return nil
		}
		if udpMap, ok := item["udp"].(map[string]interface{}); ok {
			if enabled, ok := udpMap["enabled"].(bool); ok && !enabled {
				return fmt.Errorf("出口 %s 禁用了 UDP，无法用于 UDP 转发", tag)
			}
		}
		if protocol, ok := item["protocol"].(map[string]interface{}); ok {
			kind, _ := protocol["type"].(string)
			if kind == "http" {
				return errors.New("HTTP CONNECT 出口不支持原始 UDP，请选择支持 UDP 的出口")
			}
			if finalHop && (kind == "socks5" || kind == "direct" || kind == "block") {
				return fmt.Errorf("%s 不支持作为 UDP 代理链最后一跳；例如可使用 SOCKS5 → Shadowsocks", kind)
			}
			if kind == "vless" && protocol["flow"] == "xtls-rprx-vision" {
				return errors.New("VLESS Vision 不支持 UDP 转发，请使用兼容 UDP 的路径")
			}
			return nil
		}
		kind, _ := item["type"].(string)
		memberKey := "outbounds"
		if kind == "relay" {
			memberKey = "proxies"
		}
		members, _ := item[memberKey].([]interface{})
		if kind == "relay" {
			if len(members) > 0 {
				last, _ := members[len(members)-1].(string)
				return visit(last, true)
			}
			return nil
		}
		for _, member := range members {
			tag, _ := member.(string)
			if err := visit(tag, finalHop); err != nil {
				return err
			}
		}
		return nil
	}
	return visit(startTag, false)
}

func (r RuntimeConfigurationRenderer) appendNetworkEntries(config map[string]interface{}, entries []network.RuntimeConfigurationNetworkEntry, loadedPools map[uint]*loadedPoolGraph) error {
	inbounds := config["inbounds"].([]map[string]interface{})
	ports := map[int]bool{}
	for _, inbound := range inbounds {
		listen, _ := inbound["listen"].(map[string]interface{})
		port, _ := listen["port"].(int)
		ports[port] = true
	}
	if loadedPools == nil {
		loadedPools = map[uint]*loadedPoolGraph{}
	}
	for _, entry := range entries {
		if !entry.Landing.EndpointExists {
			return fmt.Errorf("入口 %d 的落地协议不存在", entry.ID)
		}
		if !entry.Landing.NodeExists {
			return fmt.Errorf("入口 %d 的落地节点不存在", entry.ID)
		}
		if !entry.Landing.Active || !entry.Landing.NodeEnabled || network.NodeManagementClosed(entry.Landing.NodeLifecycleStatus) {
			continue
		}
		if ports[entry.Port] {
			return fmt.Errorf("入口 %d 的监听端口 %d 已占用", entry.ID, entry.Port)
		}
		ports[entry.Port] = true
		port := entry.Landing.PublicPort
		if port == 0 {
			port = entry.Landing.Port
		}
		if entry.Network == "tcp" && (entry.Landing.Protocol == "hysteria2" || entry.Landing.Protocol == "tuic") {
			return fmt.Errorf("入口 %d 的 %s 落地需要 TCP/UDP 转发", entry.ID, strings.ToUpper(entry.Landing.Protocol))
		}
		listenAddress, err := network.NormalizeProtocolListenAddress(entry.ListenAddress)
		if err != nil {
			return err
		}
		inbounds = append(inbounds, map[string]interface{}{
			"tag": networkEntryTag(entry.ID), "listen": map[string]interface{}{"address": listenAddress, "port": entry.Port},
			"udp":      map[string]interface{}{"enabled": entry.Network != "tcp"},
			"protocol": map[string]interface{}{"type": "direct", "target": entry.Landing.Address, "port": port},
		})
		if entry.ProxyPoolID != nil {
			poolState, err := r.loadOrAppendPoolGraph(config, loadedPools, entry.ProxyPool)
			if err != nil {
				return err
			}
			target, err := poolState.resolveSelector(config, networkEntryTag(entry.ID), entry.ProxyPoolSelector, entry.Network != "tcp")
			if err != nil {
				return err
			}
			appendEntryRoute(config, entry.ID, map[string]interface{}{"type": "route", "outbound": target})
		} else if entry.PathConfig != "" {
			path, err := r.decryptNetworkPath(entry.PathConfig, fmt.Sprintf("解密入口 %d 代理路径失败", entry.ID), fmt.Sprintf("入口 %d 代理路径无效", entry.ID))
			if err != nil {
				return err
			}
			if err := path.appendTo(config, entry.ID, entry.Network); err != nil {
				return fmt.Errorf("入口 %d: %w", entry.ID, err)
			}
		} else {
			appendEntryRoute(config, entry.ID, map[string]interface{}{"type": "direct"})
		}
	}
	config["inbounds"] = inbounds
	return nil
}

func (r RuntimeConfigurationRenderer) decryptNetworkPath(ciphertext, decryptMessage, invalidMessage string) (runtimeNetworkPath, error) {
	var path runtimeNetworkPath
	raw, err := r.Cipher.Decrypt(ciphertext)
	if err != nil {
		return path, errors.New(decryptMessage)
	}
	if err := json.Unmarshal([]byte(raw), &path); err != nil {
		return path, errors.New(invalidMessage)
	}
	return path, nil
}

func ConnectorAPIConfig(panelURL string, nodeID uint, apiKey string, allowInsecure bool) map[string]interface{} {
	return connectorAPIConfig(panelURL, nodeID, apiKey, allowInsecure, false, false, nil, "")
}

func validateControlLinkDetourTarget(detour string, inbounds []map[string]interface{}, config map[string]interface{}) error {
	for _, inbound := range inbounds {
		if tag, _ := inbound["tag"].(string); tag == detour {
			return fmt.Errorf("管理连接 detour 不能指向本机入站 %q（循环依赖）", detour)
		}
	}
	for _, key := range []string{"outbounds", "outbound_groups"} {
		entries, _ := config[key].([]interface{})
		for _, entry := range entries {
			item, _ := entry.(map[string]interface{})
			if tag, _ := item["tag"].(string); tag == detour {
				return nil
			}
		}
	}
	return fmt.Errorf("管理连接 detour 引用了不存在的出站或代理组 %q", detour)
}

func connectorAPIConfig(panelURL string, nodeID uint, apiKey string, allowInsecure, deviceLoad, controlLink bool, connectOpts *ControlLinkConnectOptions, resolvedDetour string) map[string]interface{} {
	events := []string{"engine.started", "engine.stopped", "engine.warning", "config.changed", "stats.sampled", "flow.started", "flow.updated", "flow.completed"}
	if deviceLoad {
		events = append(events, DeviceLoadEvent)
	}
	sourceID := fmt.Sprintf("node-%d", nodeID)
	eventSink := map[string]interface{}{
		"tag": "zboard", "type": "webhook", "url": strings.TrimRight(panelURL, "/") + "/api/zero/events",
		"events":    events,
		"source_id": sourceID, "headers": map[string]string{"authorization": "Bearer " + apiKey},
	}
	if allowInsecure {
		eventSink["allow_insecure"] = true
	}
	apiCfg := map[string]interface{}{
		"event_sinks": []interface{}{eventSink},
		"outbox_path": "/var/lib/zerodenet/event-outbox.jsonl",
	}
	if controlLink {
		if wsURL, insecure, err := ControlLinkURL(panelURL); err == nil {
			connect := map[string]interface{}{
				"urls":      []string{wsURL},
				"api_key":   apiKey,
				"source_id": sourceID,
			}
			if insecure {
				connect["allow_insecure"] = true
			}
			if strings.TrimSpace(resolvedDetour) != "" {
				connect["detour"] = strings.TrimSpace(resolvedDetour)
			}
			if connectOpts != nil {
				if connectOpts.ConnectTimeoutMS != nil && *connectOpts.ConnectTimeoutMS > 0 {
					connect["connect_timeout_ms"] = *connectOpts.ConnectTimeoutMS
				}
				if connectOpts.AnnounceHealthOnConnect != nil {
					connect["announce_health_on_connect"] = *connectOpts.AnnounceHealthOnConnect
				}
				if connectOpts.AutoSubscribeEvents != nil {
					sub := make([]string, len(*connectOpts.AutoSubscribeEvents))
					copy(sub, *connectOpts.AutoSubscribeEvents)
					connect["auto_subscribe_events"] = sub
				}
			}
			apiCfg["control"] = map[string]interface{}{"connect": connect}
		}
	}
	return apiCfg
}

func LegacyEventAPIConfig(panelURL string, nodeID uint, allowInsecure bool) map[string]interface{} {
	eventSink := map[string]interface{}{
		"tag": "zboard", "type": "webhook", "url": strings.TrimRight(panelURL, "/") + "/api/zero/events",
		"events": []string{"flow.updated", "flow.completed"}, "source_id": fmt.Sprintf("node-%d", nodeID), "api_key_env": "ZERO_PANEL_API_KEY",
	}
	if allowInsecure {
		eventSink["allow_insecure"] = true
	}
	return map[string]interface{}{"event_sinks": []interface{}{eventSink}}
}
