package meteringstore

import (
	"context"
	"errors"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/credentialstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/capabilities/metering"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type NodeReports struct {
	DB         *gorm.DB
	Expire     func(*gorm.DB, uint, time.Time) error
	QuotaEvent func(*gorm.DB, model.Subscription, string, int64, int64, int64, string, string) error
}

func (s NodeReports) Record(ctx context.Context, in metering.AuthenticatedNodeReport) (metering.NodeReportResult, error) {
	if e := EnsureIdentityFences(s.DB.WithContext(ctx), []uint{in.NodeID}); e != nil {
		return metering.NodeReportResult{}, e
	}
	var sub model.Subscription
	var record model.TrafficRecord
	duplicate := false
	quotaExhausted := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lockedNode model.Node
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedNode, in.NodeID).Error; err != nil {
			return err
		}
		if !lockedNode.IsEnabled || lockedNode.TrafficSecret == "" || lockedNode.TrafficSecretRevokedAt != nil || lockedNode.TrafficSecret != in.ExpectedCredential {
			return metering.ErrNodeReportCredentialChanged
		}
		nodeUpdates := map[string]interface{}{
			"is_online": true, "status": 1,
			"last_seen_at": in.Timestamp, "last_sync_at": in.Timestamp,
		}
		if in.Version != "" {
			nodeUpdates["version"] = in.Version
		}
		if err := tx.Model(&lockedNode).Updates(nodeUpdates).Error; err != nil {
			return err
		}
		var endpoint model.ProtocolEndpoint
		if err := tx.Where("id = ? AND node_id = ? AND is_active = ?", in.ProtocolEndpointID, lockedNode.ID, true).First(&endpoint).Error; err != nil {
			return metering.ErrProtocolEndpointUnavailable
		}

		receipts, err := readReportReceipts(tx, lockedNode.ID, []string{in.ReportID})
		if err != nil {
			return err
		}
		if len(receipts) > 0 {
			record, err = recordForReceipt(tx, receipts[0], in.ReportID)
			if err != nil {
				return err
			}
			duplicate = true
			return nil
		}
		if _, found, err := lookupColdIdentity(tx, lockedNode.ID, coldNonce, in.Nonce, false); err != nil {
			return err
		} else if found {
			return metering.ErrNodeReportNonceReplayed
		}
		var retiredNonce model.MeteringNonceReceipt
		err = tx.Where("node_id=? AND nonce=?", lockedNode.ID, in.Nonce).First(&retiredNonce).Error
		if err == nil {
			return metering.ErrNodeReportNonceReplayed
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var nonceRecord model.TrafficRecord
		err = tx.Where("node_id = ? AND nonce = ?", lockedNode.ID, in.Nonce).First(&nonceRecord).Error
		if err == nil {
			return metering.ErrNodeReportNonceReplayed
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		now := time.Now().UTC()
		if err := s.Expire(tx, in.UserID, now); err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("subscriptions.user_id = ? AND subscriptions.status = ? AND subscriptions.end_at > ? AND subscriptions.flow_used < subscriptions.flow_total", in.UserID, "active", now).
			Where("EXISTS (SELECT 1 FROM node_group_endpoints e WHERE e.protocol_endpoint_id = ? AND "+credentialstore.SubscriptionGroupMatch("subscriptions", "e.node_group_id")+")", endpoint.ID).
			Order("end_at desc").First(&sub).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return metering.ErrSubscriptionNotFound
			}
			return err
		}

		// This legacy signed API identifies a user and endpoint, not an immutable
		// credential/period. It cannot distinguish delayed traffic after recovery
		// or independent subscriptions sharing that endpoint. Reject attribution
		// rather than select the latest entitlement and charge the wrong quota.
		// A deleted service is intentionally absent from the live-subscription
		// query. Its closed accounting identity must still prevent this legacy
		// user-only API from charging delayed bytes to a newer service.
		var historicalOwner struct{ LastEntitlementEnd *time.Time }
		if e := tx.Table("account_subjects").Clauses(clause.Locking{Strength: "SHARE"}).Select("last_entitlement_end").Where("id=?", in.UserID).Take(&historicalOwner).Error; e != nil {
			return e
		}
		if historicalOwner.LastEntitlementEnd != nil {
			return metering.ErrNodeReportNeedsPrincipal
		}
		var owners []uint
		if err := tx.Model(&model.Subscription{}).Select("subscriptions.id").Where("subscriptions.user_id = ?", in.UserID).
			Where("EXISTS (SELECT 1 FROM node_group_endpoints e WHERE "+credentialstore.SubscriptionGroupMatch("subscriptions", "e.node_group_id")+" AND e.protocol_endpoint_id = ?) OR EXISTS (SELECT 1 FROM protocol_credentials c WHERE c.subscription_id = subscriptions.id AND c.node_id = ? AND c.protocol_endpoint_id = ?)", endpoint.ID, lockedNode.ID, endpoint.ID).Limit(2).Pluck("subscriptions.id", &owners).Error; err != nil {
			return err
		}
		if sub.EntitlementEpoch != 0 || len(owners) != 1 || owners[0] != sub.ID {
			return metering.ErrNodeReportNeedsPrincipal
		}
		remaining := sub.FlowTotal - sub.FlowUsed
		if remaining <= 0 {
			quotaExhausted = true
			return nil
		}
		rawBytes := metering.TrafficBytesForMode(in.UploadBytes, in.DownloadBytes, sub.TrafficCalcMode)
		if rawBytes <= 0 {
			return metering.ErrNoBillableTraffic
		}
		used, err := metering.BilledTrafficBytes(rawBytes, endpoint.MultiplierMilli)
		if err != nil {
			return err
		}
		if used > remaining {
			used = remaining
		}
		sub.FlowUsed += used
		sub = model.Subscription(entitlements.RecordQuotaExhaustion(entitlements.Subscription(sub), now))
		if err := tx.Save(&sub).Error; err != nil {
			return err
		}
		if err := s.QuotaEvent(tx, sub, "usage", -used, remaining, remaining-used, "traffic_report", in.ReportID); err != nil {
			return err
		}
		record = model.TrafficRecord{
			EntitlementEpoch:        sub.EntitlementEpoch,
			UserID:                  in.UserID,
			SubscriptionID:          sub.ID,
			NodeID:                  lockedNode.ID,
			ProtocolEndpointID:      endpoint.ID,
			ReportID:                in.ReportID,
			Nonce:                   in.Nonce,
			RawBytes:                rawBytes,
			UploadBytes:             in.UploadBytes,
			DownloadBytes:           in.DownloadBytes,
			TrafficCalcMode:         sub.TrafficCalcMode,
			ProtocolMultiplierMilli: endpoint.MultiplierMilli,
			UsedBytes:               used,
			At:                      in.Timestamp,
			Meta:                    initialDiagnosticMetadata(in.Meta),
		}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
		if err := RecordUsageProjections(tx, []model.TrafficRecord{record}); err != nil {
			return err
		}
		if err := s.Expire(tx, in.UserID, now); err != nil {
			return err
		}
		// All financial, foreign-key parent and revocation intent writes precede
		// the optional capture mutex. No new business locks may follow it.
		metadata, captured, err := collectDiagnosticMaterial(tx, in.Meta)
		if err != nil {
			return err
		}
		if metadata != record.Meta {
			changed := tx.Model(&model.TrafficRecord{}).Where("id = ?", record.ID).UpdateColumns(map[string]any{"meta": metadata, "updated_at": record.UpdatedAt})
			if changed.Error != nil {
				return changed.Error
			}
			if changed.RowsAffected != 1 {
				return ErrDiagnosticMaterial
			}
			record.Meta = metadata
		}
		if captured {
			return enqueueDiagnosticMaterial(tx, record, in.Meta, time.Now().UTC())
		}
		return nil
	})
	if err != nil {
		return metering.NodeReportResult{}, err
	}
	cycleTotal, cycleUsed := entitlements.CycleQuota(entitlements.Subscription(sub))
	return metering.NodeReportResult{Record: metering.TrafficRecord(record), Duplicate: duplicate, QuotaExhausted: quotaExhausted, FlowUsed: cycleUsed, FlowTotal: cycleTotal, SubscriptionEnd: sub.EndAt}, nil
}
