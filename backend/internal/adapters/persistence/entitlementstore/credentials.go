package entitlementstore

import (
	"errors"
	"fmt"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/networkstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/entitlements"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func EnsureCredentials(tx *gorm.DB, subscription model.Subscription, issuer entitlements.CredentialIssuer) ([]model.ProtocolCredential, error) {
	if _, transactional := tx.Statement.ConnPool.(gorm.TxCommitter); !transactional {
		var result []model.ProtocolCredential
		err := tx.Transaction(func(inner *gorm.DB) error {
			var err error
			result, err = EnsureCredentials(inner, subscription, issuer)
			return err
		})
		return result, err
	}
	// Reconciliation jobs may carry a snapshot taken before retirement, renewal
	// or plan change. Only the locked current business state can grant access.
	var current model.Subscription
	result := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", subscription.ID).Limit(1).Find(&current)
	if result.Error != nil {
		return nil, result.Error
	}
	// A stale reconciliation snapshot may outlive physical lifecycle cleanup.
	// Absence is a converged, non-granting state, not a retryable read failure.
	if result.RowsAffected == 0 {
		return nil, nil
	}
	if current.Status != "active" || current.FlowUsed >= current.FlowTotal {
		return nil, nil
	}
	subscription = current
	groups, err := networkstore.CurrentSubscriptionGroupIDs(tx, subscription)
	if err != nil {
		return nil, err
	}
	endpoints, err := networkstore.CurrentCredentialEndpoints(tx, groups...)
	if err != nil {
		return nil, err
	}

	var roots []model.ProtocolCredential
	if subscription.CredentialMaterialMode == 1 {
		if err := tx.Where("subscription_id=? AND current_scope=1 AND material_scope=1", subscription.ID).Find(&roots).Error; err != nil {
			return nil, err
		}
	}
	var enabled model.SystemConfig
	if len(roots) == 0 && subscription.CredentialMaterialMode != 2 {
		if err := tx.Where("config_key=?", "subscription_credential_material_enabled").Limit(1).Find(&enabled).Error; err != nil {
			return nil, err
		}
	}
	var legacyCount int64
	if enabled.Value == "true" && len(roots) == 0 {
		if e := tx.Model(&model.ProtocolCredential{}).Where("subscription_id=? AND entitlement_epoch=? AND material_version=0", subscription.ID, subscription.EntitlementEpoch).Count(&legacyCount).Error; e != nil {
			return nil, e
		}
	}
	if len(roots) > 0 || subscription.CredentialMaterialMode == 1 || (enabled.Value == "true" && subscription.CredentialMaterialMode != 2 && legacyCount == 0) {
		root, err := prepareSubscriptionMaterial(tx, subscription, issuer)
		if err != nil {
			return nil, err
		}
		if root.EntitlementEpoch != subscription.EntitlementEpoch {
			return nil, errors.New("subscription material epoch mismatch")
		}
		if err := tx.Model(&model.ProtocolCredential{}).Where("id=?", root.ID).Updates(map[string]any{"status": "active", "expires_at": subscription.EndAt, "revoked_at": nil}).Error; err != nil {
			return nil, err
		}
		if e := reconcileMaterialGroup(tx, &root, subscription); e != nil {
			return nil, e
		}
		root.Status, root.ExpiresAt = "active", subscription.EndAt
		return materialCredentialBindings(root, endpoints, issuer)
	}
	credentials := make([]model.ProtocolCredential, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if !issuer.Supports(endpoint.Protocol) {
			continue
		}
		targetStatus := issuer.Status(endpoint.Protocol, endpoint.MieruPrincipalReady)
		var credential model.ProtocolCredential
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("subscription_id = ? AND protocol_endpoint_id = ? AND current_scope = ?", subscription.ID, endpoint.ID, 1).
			First(&credential).Error
		if err == nil {
			if credential.EntitlementEpoch != subscription.EntitlementEpoch {
				return nil, errors.New("credential entitlement epoch mismatch")
			}
			updates := map[string]interface{}{
				"user_id":     subscription.UserID,
				"node_id":     endpoint.NodeID,
				"listen_port": endpoint.Port,
				"public_port": endpoint.PublicPort,
				"status":      targetStatus,
				"expires_at":  subscription.EndAt,
				"revoked_at":  nil,
			}
			if credential.NodeID != endpoint.NodeID {
				updates["principal_lookup_version"] = 0
				updates["principal_digest"] = ""
				updates["secret_principal_digest"] = ""
			}
			if err := tx.Model(&credential).Updates(updates).Error; err != nil {
				return nil, err
			}
			credential.UserID = subscription.UserID
			credential.NodeID = endpoint.NodeID
			credential.ListenPort = endpoint.Port
			credential.PublicPort = endpoint.PublicPort
			credential.Status = targetStatus
			credential.ExpiresAt = subscription.EndAt
			credential.RevokedAt = nil
			credentials = append(credentials, credential)
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}

		secret, err := issuer.Secret(endpoint.Protocol, endpoint.ServerConfig)
		if err != nil {
			return nil, err
		}
		encryptedSecret, err := issuer.Encrypt(secret)
		if err != nil {
			return nil, err
		}
		listenPort, publicPort := endpoint.Port, endpoint.PublicPort
		credentialID := fmt.Sprintf("subscription-%d-endpoint-%d", subscription.ID, endpoint.ID)
		if subscription.EntitlementEpoch > 0 {
			credentialID += fmt.Sprintf("-epoch-%d", subscription.EntitlementEpoch)
		}
		credential = model.ProtocolCredential{
			EntitlementEpoch:   subscription.EntitlementEpoch,
			SubscriptionID:     subscription.ID,
			UserID:             subscription.UserID,
			ProtocolEndpointID: endpoint.ID,
			NodeID:             endpoint.NodeID,
			CredentialID:       credentialID,
			PrincipalKey:       fmt.Sprintf("subscription:%d:endpoint:%d", subscription.ID, endpoint.ID),
			Secret:             encryptedSecret,
			ListenPort:         listenPort,
			PublicPort:         publicPort,
			Status:             targetStatus,
			ExpiresAt:          subscription.EndAt,
		}
		credential.DeliveryRequired = true
		credential.SecretPrincipalDigest = entitlements.RetiredPrincipalHash(endpoint.NodeID, secret)
		credential.PrincipalLookupVersion = 1
		if err := tx.Create(&credential).Error; err != nil {
			return nil, err
		}
		credentials = append(credentials, credential)
	}
	return credentials, nil
}
