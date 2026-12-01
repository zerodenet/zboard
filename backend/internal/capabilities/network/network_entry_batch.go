package network

import (
	"context"
	"fmt"
	"strings"
)

type NetworkEntryBatchPort struct {
	EndpointID uint   `json:"endpoint_id"`
	Port       int    `json:"port"`
	PublicPort int    `json:"public_port"`
	Network    string `json:"network"`
	Name       string `json:"name"`
}

type NetworkEntryBatchRequest struct {
	NodeID        uint                    `json:"node_id"`
	Address       string                  `json:"address"`
	ListenAddress string                  `json:"listen_address"`
	Ports         []NetworkEntryBatchPort `json:"ports"`
}

type networkEntryBatchRepository interface {
	CommitNetworkEntryBatch(context.Context, uint, []NetworkEntryMutationChange) ([]NetworkEntryMutationResult, error)
}

func (s NetworkEntryMutations) CreateBatch(ctx context.Context, actor uint, batch NetworkEntryBatchRequest) ([]NetworkEntryMutationResult, error) {
	repo, ok := s.Repository.(networkEntryBatchRepository)
	if !ok || actor == 0 {
		return nil, ErrNetworkEntryMutationUnavailable
	}
	if len(batch.Ports) == 0 || len(batch.Ports) > 100 {
		return nil, &NetworkEntryMutationValidation{Message: "每次需填写 1–100 条转发。"}
	}
	listen, err := NormalizeProtocolListenAddress(batch.ListenAddress)
	if err != nil {
		return nil, &NetworkEntryMutationValidation{Message: "请输入有效的 IX 本地 IPv4 或 IPv6 监听地址。"}
	}
	now := s.now()
	changes := make([]NetworkEntryMutationChange, 0, len(batch.Ports))
	listeners, publicPorts := make(map[int]bool), make(map[int]bool)
	for i, port := range batch.Ports {
		entry := NetworkEntryMutationRequest{
			DeploymentMode: "managed", Enabled: true, NodeID: batch.NodeID, Address: strings.TrimSpace(batch.Address),
			EndpointID: port.EndpointID, Port: port.Port, PublicPort: port.PublicPort, Network: port.Network, Name: strings.TrimSpace(port.Name),
		}
		if entry.PublicPort == 0 {
			entry.PublicPort = entry.Port
		}
		if entry.Name == "" {
			entry.Name = fmt.Sprintf("IX %d", entry.PublicPort)
		}
		if entry.Network == "" {
			entry.Network = "tcp_udp"
		}
		if err := validateNetworkEntryMutationRequest(entry); err != nil {
			return nil, fmt.Errorf("第 %d 行: %w", i+1, err)
		}
		if listeners[entry.Port] || publicPorts[entry.PublicPort] {
			return nil, &NetworkEntryMutationValidation{Message: fmt.Sprintf("第 %d 行的 IX 监听端口或前置对外端口在本批次中重复。", i+1)}
		}
		listeners[entry.Port], publicPorts[entry.PublicPort] = true, true
		changes = append(changes, NetworkEntryMutationChange{Now: now, Entry: NetworkEntryRecord{
			DeploymentMode: entry.DeploymentMode, NodeID: entry.NodeID, EndpointID: entry.EndpointID,
			Network: entry.Network, Name: entry.Name, Address: entry.Address, ListenAddress: listen,
			Port: entry.Port, PublicPort: entry.PublicPort, Enabled: true,
		}})
	}
	return repo.CommitNetworkEntryBatch(ctx, actor, changes)
}
