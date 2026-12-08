package networkstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type PortForwards struct{ DB *gorm.DB }

type PortForwardView struct {
	model.PortForward
	NodeName  string `json:"node_name"`
	BytesUp   *int64 `json:"bytes_up"`
	BytesDown *int64 `json:"bytes_down"`
	Observed  bool   `json:"observed"`
	Pending   bool   `json:"pending"`
	LastError string `json:"last_error"`
}

func (s PortForwards) List(ctx context.Context, actor uint, from, to int64) ([]PortForwardView, error) {
	if _, err := nodeAdministrator(s.DB.WithContext(ctx), actor); err != nil {
		return nil, err
	}
	out := []PortForwardView{}
	usage := s.DB.Model(&model.PortForwardHour{}).
		Select("port_forward_id, SUM(bytes_up) AS bytes_up, SUM(bytes_down) AS bytes_down").
		Where("hour >= ? AND hour < ?", from, to).Group("port_forward_id")
	err := s.DB.WithContext(ctx).Table("port_forwards").
		Select("port_forwards.*, nodes.name AS node_name, usage_totals.bytes_up, usage_totals.bytes_down, CASE WHEN usage_totals.port_forward_id IS NULL THEN FALSE ELSE TRUE END AS observed, CASE WHEN node_config_publishes.node_id IS NULL THEN FALSE ELSE TRUE END AS pending, COALESCE(node_config_publishes.last_error, '') AS last_error").
		Joins("JOIN nodes ON nodes.id = port_forwards.node_id").
		Joins("LEFT JOIN (?) AS usage_totals ON usage_totals.port_forward_id = port_forwards.id", usage).
		Joins("LEFT JOIN node_config_publishes ON node_config_publishes.node_id = nodes.id").
		Order("port_forwards.id DESC").Scan(&out).Error
	return out, err
}

func (s PortForwards) Create(ctx context.Context, actor uint, batch network.PortForwardBatch) ([]model.PortForward, error) {
	if err := batch.Normalize(); err != nil {
		return nil, err
	}
	rows := make([]model.PortForward, 0, len(batch.Mappings))
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := nodeAdministrator(tx, actor); err != nil {
			return err
		}
		node, err := lockNodeAdministration(tx, batch.NodeID)
		if err != nil {
			return err
		}
		if !node.IsEnabled {
			return &network.NetworkEntryMutationValidation{Message: "监听节点尚未启用。"}
		}
		for i, mapping := range batch.Mappings {
			if portForwardTargetsListener(node.Address, batch.ListenAddress, mapping) {
				return &network.NetworkEntryMutationValidation{Message: fmt.Sprintf("第 %d 行的目标指回监听端口。", i+1)}
			}
			if err := networkEntryMutationPortAvailable(tx, node.ID, mapping.Port, 0); err != nil {
				return err
			}
			rows = append(rows, model.PortForward{NodeID: node.ID, ListenAddress: batch.ListenAddress, Port: mapping.Port, TargetAddress: mapping.TargetAddress, TargetPort: mapping.TargetPort, Enabled: true})
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		return EnqueuePublication(tx, node.ID, 0, actor)
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func portForwardTargetsListener(nodeAddress, listenAddress string, mapping network.PortForwardMapping) bool {
	target := net.ParseIP(mapping.TargetAddress)
	self := strings.EqualFold(mapping.TargetAddress, nodeAddress) || target != nil && (target.IsLoopback() || target.IsUnspecified() || target.Equal(net.ParseIP(listenAddress)))
	return self && mapping.Port == mapping.TargetPort
}

func (s PortForwards) Update(ctx context.Context, actor, id uint, update network.PortForwardUpdate) error {
	return s.mutate(ctx, actor, id, func(tx *gorm.DB, row model.PortForward, node model.Node) (bool, error) {
		batch := network.PortForwardBatch{NodeID: node.ID, ListenAddress: update.ListenAddress, Mappings: []network.PortForwardMapping{update.PortForwardMapping}}
		if err := batch.Normalize(); err != nil {
			return false, err
		}
		mapping := batch.Mappings[0]
		if portForwardTargetsListener(node.Address, batch.ListenAddress, mapping) {
			return false, &network.NetworkEntryMutationValidation{Message: "目标指回监听端口。"}
		}
		if row.ListenAddress == batch.ListenAddress && row.Port == mapping.Port && row.TargetAddress == mapping.TargetAddress && row.TargetPort == mapping.TargetPort {
			return false, nil
		}
		if row.Enabled && !node.IsEnabled {
			return false, &network.NetworkEntryMutationValidation{Message: "监听节点尚未启用。"}
		}
		if row.Port != mapping.Port {
			if err := networkEntryMutationPortAvailable(tx, node.ID, mapping.Port, 0); err != nil {
				return false, err
			}
		}
		err := tx.Model(&row).Updates(map[string]any{
			"listen_address": batch.ListenAddress, "port": mapping.Port,
			"target_address": mapping.TargetAddress, "target_port": mapping.TargetPort,
		}).Error
		return row.Enabled, err
	})
}

// A nil enabled value deletes the rule. Its accumulated usage retains its ID.
func (s PortForwards) Change(ctx context.Context, actor, id uint, enabled *bool) error {
	return s.mutate(ctx, actor, id, func(tx *gorm.DB, row model.PortForward, node model.Node) (bool, error) {
		if enabled == nil {
			return true, tx.Delete(&row).Error
		}
		if row.Enabled == *enabled {
			return false, nil
		}
		if *enabled && !node.IsEnabled {
			return false, &network.NetworkEntryMutationValidation{Message: "监听节点尚未启用。"}
		}
		return true, tx.Model(&row).Update("enabled", *enabled).Error
	})
}

func (s PortForwards) mutate(ctx context.Context, actor, id uint, apply func(*gorm.DB, model.PortForward, model.Node) (bool, error)) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := nodeAdministrator(tx, actor); err != nil {
			return err
		}
		var row model.PortForward
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return network.ErrPortForwardMissing
			}
			return err
		}
		node, err := lockNodeAdministration(tx, row.NodeID)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return network.ErrPortForwardMissing
			}
			return err
		}
		publish, err := apply(tx, row, node)
		if err != nil || !publish {
			return err
		}
		return EnqueuePublication(tx, node.ID, 0, actor)
	})
}

func (s PortForwards) RecordTraffic(ctx context.Context, samples []network.PortForwardSample) error {
	if len(samples) == 0 {
		return nil
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, sample := range samples {
			if sample.Kind == network.TunnelKindNetworkEntry {
				if err := recordNetworkEntrySample(tx, sample); err != nil {
					return err
				}
				continue
			}
			if err := recordPortForwardSample(tx, sample); err != nil {
				return err
			}
		}
		return nil
	})
}

func recordNetworkEntrySample(tx *gorm.DB, sample network.PortForwardSample) error {
	var count int64
	if err := tx.Model(&model.ProtocolEndpoint{}).Where("service_kind = ? AND node_id = ? AND (legacy_entry_id = ? OR id = ?)", "forward", sample.NodeID, sample.ForwardID, sample.ForwardID).Count(&count).Error; err != nil || count == 0 {
		return err
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("entry/%d/%d/%q/%q", sample.NodeID, sample.ForwardID, sample.CoreID, sample.FlowID)))
	cursor := model.NetworkEntryFlowCursor{ID: hex.EncodeToString(digest[:])}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&cursor).Error; err != nil {
		return err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cursor, "id = ?", cursor.ID).Error; err != nil {
		return err
	}
	up := max(sample.BytesUp-cursor.BytesUp, 0)
	down := max(sample.BytesDown-cursor.BytesDown, 0)
	if up != 0 || down != 0 {
		if err := tx.Model(&cursor).Updates(map[string]any{"bytes_up": cursor.BytesUp + up, "bytes_down": cursor.BytesDown + down}).Error; err != nil {
			return err
		}
	}
	hour := model.NetworkEntryHour{NetworkEntryID: sample.ForwardID, Hour: sample.At.UTC().Truncate(time.Hour).Unix(), BytesUp: up, BytesDown: down}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "network_entry_id"}, {Name: "hour"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bytes_up":   gorm.Expr("bytes_up + ?", up),
			"bytes_down": gorm.Expr("bytes_down + ?", down),
		}),
	}).Create(&hour).Error
}

func recordPortForwardSample(tx *gorm.DB, sample network.PortForwardSample) error {
	var count int64
	if err := tx.Model(&model.PortForward{}).Where("id = ? AND node_id = ?", sample.ForwardID, sample.NodeID).Count(&count).Error; err != nil || count == 0 {
		return err
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%q/%q", sample.NodeID, sample.ForwardID, sample.CoreID, sample.FlowID)))
	cursor := model.PortForwardFlowCursor{ID: hex.EncodeToString(digest[:])}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&cursor).Error; err != nil {
		return err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cursor, "id = ?", cursor.ID).Error; err != nil {
		return err
	}
	up := max(sample.BytesUp-cursor.BytesUp, 0)
	down := max(sample.BytesDown-cursor.BytesDown, 0)
	if up != 0 || down != 0 {
		if err := tx.Model(&cursor).Updates(map[string]any{"bytes_up": cursor.BytesUp + up, "bytes_down": cursor.BytesDown + down}).Error; err != nil {
			return err
		}
	}
	hour := model.PortForwardHour{PortForwardID: sample.ForwardID, Hour: sample.At.UTC().Truncate(time.Hour).Unix(), BytesUp: up, BytesDown: down}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "port_forward_id"}, {Name: "hour"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bytes_up":   gorm.Expr("bytes_up + ?", up),
			"bytes_down": gorm.Expr("bytes_down + ?", down),
		}),
	}).Create(&hour).Error
}
