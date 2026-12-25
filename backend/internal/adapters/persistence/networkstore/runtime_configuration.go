package networkstore

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
)

type RuntimeConfiguration struct {
	DB *gorm.DB
}

func (s RuntimeConfiguration) LoadRuntimeConfiguration(ctx context.Context, nodeID uint, now time.Time, credentialProtocols []string) (network.RuntimeConfigurationSnapshot, error) {
	if s.DB == nil {
		return network.RuntimeConfigurationSnapshot{}, network.ErrRuntimeConfigurationUnavailable
	}
	var result network.RuntimeConfigurationSnapshot
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var installation model.Installation
		if err := tx.Select("site_url").First(&installation, 1).Error; err != nil {
			return err
		}
		result.SiteURL = installation.SiteURL
		var nodeRow struct {
			Config string
		}
		if err := tx.Model(&model.Node{}).Select("config").Where("id = ?", nodeID).Take(&nodeRow).Error; err == nil {
			result.NodeConfig = nodeRow.Config
		}
		if err := tx.Model(&model.PortForward{}).Select("id, listen_address, port, target_address, target_port").
			Where("node_id = ? AND enabled = ?", nodeID, true).Order("id ASC").Scan(&result.PortForwards).Error; err != nil {
			return err
		}

		var endpoints []model.ProtocolEndpoint
		if err := tx.Where("node_id = ? AND is_active = ? AND service_kind <> ?", nodeID, true, "forward").
			Order("id asc").Find(&endpoints).Error; err != nil {
			return err
		}
		result.Endpoints = make([]network.RuntimeConfigurationEndpoint, 0, len(endpoints))
		endpointIDs := make([]uint, 0, len(endpoints))
		for _, endpoint := range endpoints {
			endpointIDs = append(endpointIDs, endpoint.ID)
		}

		type certificateRow struct {
			ProtocolEndpointID uint
			Status             string
			CertPath           string
			KeyPath            string
			NotAfter           *time.Time
		}
		var certificates []certificateRow
		if err := tx.Table("certificate_protocol_endpoints").
			Select("certificate_protocol_endpoints.protocol_endpoint_id, managed_certificates.status, managed_certificates.cert_path, managed_certificates.key_path, managed_certificates.not_after").
			Joins("JOIN managed_certificates ON managed_certificates.id = certificate_protocol_endpoints.managed_certificate_id").
			Where("certificate_protocol_endpoints.protocol_endpoint_id IN ?", endpointIDs).
			Scan(&certificates).Error; err != nil {
			return err
		}
		certificateByEndpoint := make(map[uint]network.RuntimeConfigurationCertificate, len(certificates))
		for _, row := range certificates {
			certificateByEndpoint[row.ProtocolEndpointID] = network.RuntimeConfigurationCertificate{
				Status: row.Status, CertPath: row.CertPath, KeyPath: row.KeyPath, NotAfter: row.NotAfter,
			}
		}

		type subscriptionCountRow struct {
			ProtocolEndpointID uint
			Count              int64
		}
		var subscriptionCounts []subscriptionCountRow
		if err := tx.Table(CredentialMembershipSQL+" AS node_group_endpoints").
			Select("node_group_endpoints.protocol_endpoint_id, COUNT(DISTINCT subscriptions.id) AS count").
			Joins("JOIN subscriptions ON "+credentialstore.SubscriptionGroupMatch("subscriptions", "node_group_endpoints.node_group_id")).
			Where("node_group_endpoints.protocol_endpoint_id IN ?", endpointIDs).
			Where("subscriptions.status = ? AND subscriptions.end_at > ? AND subscriptions.flow_used < subscriptions.flow_total", "active", now).
			Group("node_group_endpoints.protocol_endpoint_id").Scan(&subscriptionCounts).Error; err != nil {
			return err
		}
		activeSubscriptionCount := make(map[uint]int64, len(subscriptionCounts))
		for _, row := range subscriptionCounts {
			activeSubscriptionCount[row.ProtocolEndpointID] = row.Count
		}

		type credentialRow struct {
			MaterialVersion    uint16
			ID                 uint
			SubscriptionID     uint
			ProtocolEndpointID uint
			PrincipalKey       string
			Secret             string
			ListenPort         int
			PublicPort         int
			PolicyRevision     uint64
			SpeedLimitMbps     int
			DeviceLimit        int
		}
		var credentials []credentialRow
		if err := credentialstore.Bindings(tx, now).
			Select("protocol_credentials.material_version, protocol_credentials.id, protocol_credentials.subscription_id, protocol_credentials.protocol_endpoint_id, protocol_credentials.principal_key, protocol_credentials.secret, protocol_credentials.listen_port, protocol_credentials.public_port, subscriptions.kernel_policy_revision AS policy_revision, subscriptions.speed_limit_mbps, subscriptions.device_limit").
			Joins("JOIN subscriptions ON subscriptions.id = protocol_credentials.subscription_id").
			Where(credentialstore.SubscriptionCredentialMatch("subscriptions", "protocol_credentials.protocol_endpoint_id")).
			Where("protocol_credentials.protocol_endpoint_id IN ?", endpointIDs).
			Where("protocol_credentials.status = ? AND protocol_credentials.revoked_at IS NULL AND protocol_credentials.expires_at > ?", "active", now).
			Where("subscriptions.status = ? AND subscriptions.end_at > ? AND subscriptions.flow_used < subscriptions.flow_total", "active", now).
			Order("protocol_credentials.id asc").Scan(&credentials).Error; err != nil {
			return err
		}
		subscriptionIDs := make([]uint, 0, len(credentials))
		seenSubscriptions := make(map[uint]struct{}, len(credentials))
		for _, row := range credentials {
			if _, exists := seenSubscriptions[row.SubscriptionID]; exists {
				continue
			}
			seenSubscriptions[row.SubscriptionID] = struct{}{}
			subscriptionIDs = append(subscriptionIDs, row.SubscriptionID)
		}
		type credentialCountRow struct {
			SubscriptionID uint
			Count          int64
		}
		var credentialCounts []credentialCountRow
		if len(subscriptionIDs) > 0 {
			if err := credentialstore.Bindings(tx, now).
				Select("protocol_credentials.subscription_id, COUNT(DISTINCT protocol_credentials.protocol_endpoint_id) AS count").
				Joins("JOIN protocol_endpoints ON protocol_endpoints.id = protocol_credentials.protocol_endpoint_id").
				Where("protocol_credentials.subscription_id IN ? AND protocol_credentials.status = ? AND protocol_credentials.revoked_at IS NULL AND protocol_credentials.expires_at > ?", subscriptionIDs, "active", now).
				Where("LOWER(protocol_endpoints.protocol) IN ?", credentialProtocols).
				Group("protocol_credentials.subscription_id").Scan(&credentialCounts).Error; err != nil {
				return err
			}
		}
		activeCredentialCount := make(map[uint]int64, len(credentialCounts))
		for _, row := range credentialCounts {
			activeCredentialCount[row.SubscriptionID] = row.Count
		}
		credentialsByEndpoint := make(map[uint][]network.RuntimeConfigurationCredential)
		for _, row := range credentials {
			credentialsByEndpoint[row.ProtocolEndpointID] = append(credentialsByEndpoint[row.ProtocolEndpointID], network.RuntimeConfigurationCredential{
				MaterialVersion: row.MaterialVersion, ID: row.ID, SubscriptionID: row.SubscriptionID, PrincipalKey: row.PrincipalKey, Secret: row.Secret,
				ListenPort: row.ListenPort, PublicPort: row.PublicPort, PolicyRevision: row.PolicyRevision,
				SpeedLimitMbps: row.SpeedLimitMbps, DeviceLimit: row.DeviceLimit,
				SoleActiveCredential: activeCredentialCount[row.SubscriptionID] == 1,
			})
		}

		var entries []model.ProtocolEndpoint
		if err := tx.Where("node_id = ? AND is_active = ? AND service_kind = ? AND deployment_mode = ?", nodeID, true, "forward", "managed").
			Order("COALESCE(legacy_entry_id, id) asc").Find(&entries).Error; err != nil {
			return err
		}
		landingIDs := make([]uint, 0, len(entries))
		poolIDs := make([]uint, 0, len(entries)+len(endpoints))
		seenPools := make(map[uint]struct{}, len(entries)+len(endpoints))
		addPoolID := func(id *uint) {
			if id == nil || *id == 0 {
				return
			}
			if _, exists := seenPools[*id]; exists {
				return
			}
			seenPools[*id] = struct{}{}
			poolIDs = append(poolIDs, *id)
		}
		for _, endpoint := range endpoints {
			addPoolID(endpoint.EgressProxyPoolID)
		}
		for _, entry := range entries {
			if entry.ParentProtocolID != nil && *entry.ParentProtocolID != 0 {
				landingIDs = append(landingIDs, *entry.ParentProtocolID)
			}
			addPoolID(entry.EgressProxyPoolID)
		}
		var controlLinkPoolID *uint
		var eventPoolID uint
		if trimmedCfg := strings.TrimSpace(result.NodeConfig); trimmedCfg != "" && trimmedCfg != "{}" && trimmedCfg != "null" {
			var nodeCfg struct {
				Event struct {
					Mode   string
					PoolID uint `json:"pool_id"`
				} `json:"event_egress"`
				ControlLink *struct {
					DetourProxyPoolID *uint `json:"detour_proxy_pool_id"`
				} `json:"control_link"`
			}
			if json.Unmarshal([]byte(trimmedCfg), &nodeCfg) == nil {
				if nodeCfg.Event.Mode == "fixed_proxy" {
					eventPoolID = nodeCfg.Event.PoolID
				}
				if nodeCfg.ControlLink != nil && nodeCfg.ControlLink.DetourProxyPoolID != nil && *nodeCfg.ControlLink.DetourProxyPoolID > 0 {
					id := *nodeCfg.ControlLink.DetourProxyPoolID
					controlLinkPoolID = &id
					addPoolID(controlLinkPoolID)
					if nodeCfg.Event.Mode == "follow_control" {
						eventPoolID = id
					}
				}
			}
		}
		if eventPoolID != 0 {
			var pool model.NodeProxyPool
			q := boundProxyPools(tx.Model(&model.NodeProxyPool{}), nodeID).Where("node_proxy_pools.id=?", eventPoolID).Limit(1).Find(&pool)
			if q.Error != nil {
				return q.Error
			}
			if pool.ID != 0 {
				result.EventProxyPool = &network.RuntimeConfigurationProxyPool{ID: pool.ID, NodeID: pool.NodeID, Name: pool.Name, Config: pool.Config}
			}
		}
		var pools []model.NodeProxyPool
		if len(poolIDs) > 0 {
			if err := tx.Where("id IN ?", poolIDs).Find(&pools).Error; err != nil {
				return err
			}
		}
		poolByID := make(map[uint]model.NodeProxyPool, len(pools))
		for _, pool := range pools {
			poolByID[pool.ID] = pool
		}
		if controlLinkPoolID != nil {
			if pool, exists := poolByID[*controlLinkPoolID]; exists {
				result.ControlLinkProxyPool = &network.RuntimeConfigurationProxyPool{ID: pool.ID, NodeID: pool.NodeID, Name: pool.Name, Config: pool.Config}
			}
		}

		for _, endpoint := range endpoints {
			item := network.RuntimeConfigurationEndpoint{
				DeliveryRevision: endpoint.DeliveryRevision,
				ID:               endpoint.ID, NodeID: endpoint.NodeID, Protocol: endpoint.Protocol, Address: endpoint.Address,
				ListenAddress: endpoint.ListenAddress,
				Port:          endpoint.Port, PublicPort: endpoint.PublicPort, MieruPrincipalReady: endpoint.MieruPrincipalReady,
				ServerConfig: endpoint.ServerConfig, ClientConfig: endpoint.ClientConfig, EgressConfig: endpoint.EgressConfig,
				EgressProxyPoolID: endpoint.EgressProxyPoolID, EgressPoolSelector: endpoint.EgressPoolSelector,
				ActiveSubscriptionCount: activeSubscriptionCount[endpoint.ID],
				Credentials:             credentialsByEndpoint[endpoint.ID],
			}
			if certificate, exists := certificateByEndpoint[endpoint.ID]; exists {
				copy := certificate
				item.Certificate = &copy
			}
			if endpoint.EgressProxyPoolID != nil {
				if pool, exists := poolByID[*endpoint.EgressProxyPoolID]; exists {
					item.EgressProxyPool = &network.RuntimeConfigurationProxyPool{ID: pool.ID, NodeID: pool.NodeID, Name: pool.Name, Config: pool.Config}
				}
			}
			result.Endpoints = append(result.Endpoints, item)
		}

		var landings []model.ProtocolEndpoint
		if len(landingIDs) > 0 {
			if err := tx.Where("id IN ?", landingIDs).Find(&landings).Error; err != nil {
				return err
			}
		}
		landingByID := make(map[uint]model.ProtocolEndpoint, len(landings))
		landingNodeIDs := make([]uint, 0, len(landings))
		for _, landing := range landings {
			landingByID[landing.ID] = landing
			landingNodeIDs = append(landingNodeIDs, landing.NodeID)
		}
		var landingNodes []model.Node
		if len(landingNodeIDs) > 0 {
			if err := tx.Where("id IN ?", landingNodeIDs).Find(&landingNodes).Error; err != nil {
				return err
			}
		}
		landingNodeByID := make(map[uint]model.Node, len(landingNodes))
		for _, landingNode := range landingNodes {
			landingNodeByID[landingNode.ID] = landingNode
		}
		result.NetworkEntries = make([]network.RuntimeConfigurationNetworkEntry, 0, len(entries))
		for _, entry := range entries {
			var endpointID uint
			if entry.ParentProtocolID != nil {
				endpointID = *entry.ParentProtocolID
			}
			item := network.RuntimeConfigurationNetworkEntry{
				Address: entry.Address, PublicPort: entry.PublicPort, ID: entry.ForwardPublicID(), NodeID: entry.NodeID, EndpointID: endpointID, Network: entry.ForwardNetwork, ListenAddress: entry.ListenAddress,
				Port: entry.Port, ProxyPoolID: entry.EgressProxyPoolID, ProxyPoolSelector: entry.EgressPoolSelector, PathConfig: entry.ForwardPathConfig,
			}
			if landing, exists := landingByID[endpointID]; exists {
				item.Landing.EndpointExists = true
				item.Landing.Protocol = landing.Protocol
				item.Landing.Address = landing.Address
				item.Landing.Port = landing.Port
				item.Landing.PublicPort = landing.PublicPort
				item.Landing.Active = landing.IsActive
				if landingNode, exists := landingNodeByID[landing.NodeID]; exists {
					item.Landing.NodeExists = true
					item.Landing.NodeEnabled = landingNode.IsEnabled
					item.Landing.NodeLifecycleStatus = landingNode.LifecycleStatus
				}
			}
			if entry.EgressProxyPoolID != nil {
				if pool, exists := poolByID[*entry.EgressProxyPoolID]; exists {
					item.ProxyPool = &network.RuntimeConfigurationProxyPool{ID: pool.ID, NodeID: pool.NodeID, Name: pool.Name, Config: pool.Config}
				}
			}
			result.NetworkEntries = append(result.NetworkEntries, item)
		}
		return nil
	})
	return result, err
}
