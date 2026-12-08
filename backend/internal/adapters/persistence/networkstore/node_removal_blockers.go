package networkstore

import (
	"fmt"
	"strconv"
	"time"

	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/jobstore"
	"github.com/zerodenet/zboard/backend/internal/capabilities/jobs"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func nodeRemovalBlockers(tx *gorm.DB, nodeID uint, endpointIDs []uint) (map[string]int64, error) {
	blockers, _, err := nodeRemovalBlockersWithOptions(tx, nodeID, endpointIDs, true, true)
	return blockers, err
}

func nodeRemovalBlockersWithOptions(tx *gorm.DB, nodeID uint, endpointIDs []uint, blockExpiredLease, lock bool) (map[string]int64, int64, error) {
	blockers := map[string]int64{}
	dnsIDs := tx.Model(&model.ManagedDNSRecord{}).Select("id").Where("node_id = ?", nodeID)
	certIDs := tx.Model(&model.ManagedCertificate{}).Select("id").Where("node_id = ?", nodeID)
	queries := map[string]*gorm.DB{
		"shared_certificate_references": tx.Table("certificate_protocol_endpoints AS c").Joins("JOIN managed_certificates AS m ON m.id = c.managed_certificate_id").Joins("JOIN protocol_endpoints AS p ON p.id = c.protocol_endpoint_id").Where("m.node_id = ? AND p.node_id <> ?", nodeID, nodeID),
		"kernel_operations":             tx.Model(&model.NodeOperation{}).Where("node_id = ? AND status = ?", nodeID, "running"),
		"protocol_deployments":          tx.Model(&model.ProtocolDeployment{}).Where("node_id = ? AND status = ?", nodeID, "running"),
		"certificate_operations":        tx.Model(&model.CertificateOperation{}).Where("node_id = ? OR managed_certificate_id IN (?)", nodeID, certIDs).Where("status = ? OR EXISTS (?)", "running", unconfirmedOperationEvidence(tx, network.CertificateOperation)),
		"dns_operations":                tx.Model(&model.ProviderOperation{}).Where("resource_type = ? AND resource_id IN (?)", "dns_record", dnsIDs).Where("status = ? OR EXISTS (?)", "running", unconfirmedOperationEvidence(tx, network.DNSOperation)),
		"active_dns":                    tx.Model(&model.ManagedDNSRecord{}).Where("node_id = ? AND status = ?", nodeID, "syncing"),
		"active_certificates":           tx.Model(&model.ManagedCertificate{}).Where("node_id = ? AND status IN ?", nodeID, []string{"issuing", "renewing"}),
	}
	targets := make([]string, 0, len(endpointIDs))
	for _, id := range endpointIDs {
		targets = append(targets, strconv.FormatUint(uint64(id), 10))
	}
	queries["admin_tasks"] = tx.Table("tasks").Joins("JOIN task_items ON task_items.task_id = tasks.id").Where("tasks.status IN ? OR task_items.status = ?", []int16{0, 1}, 1).Where("(task_items.target_type = ? AND task_items.target_id = ?) OR (task_items.target_type = ? AND task_items.target_id IN ?)", "node", strconv.FormatUint(uint64(nodeID), 10), "protocol_endpoint", targets).Distinct("tasks.id")
	// Resolve the node-local keys before querying the global ledger. OR-ed IN
	// subqueries make MySQL scan the entire job history despite job_resource.
	resources := []string{fmt.Sprintf("node:%d", nodeID), fmt.Sprintf("node-publish:%d", nodeID)}
	for _, source := range []struct {
		value    any
		prefixes []string
	}{{&model.ManagedDNSRecord{}, []string{"dns:", "dns-inspection:"}}, {&model.ManagedCertificate{}, []string{"certificate:"}}} {
		var ids []uint
		if err := tx.Model(source.value).Where("node_id = ?", nodeID).Pluck("id", &ids).Error; err != nil {
			return nil, 0, err
		}
		for _, id := range ids {
			for _, prefix := range source.prefixes {
				resources = append(resources, prefix+strconv.FormatUint(uint64(id), 10))
			}
		}
	}
	queries["unverified_jobs"] = tx.Model(&jobstore.Record{}).Where("owner = ? AND state NOT IN ?", "system", []jobs.State{jobs.Succeeded, jobs.Failed, jobs.Canceled}).Where("resource IN ?", resources)
	for name, q := range queries {
		var count int64
		if err := q.Count(&count).Error; err != nil {
			return nil, 0, err
		}
		if count > 0 {
			blockers[name] = count
		}
	}
	var publications []model.NodeConfigPublish
	pubQuery := tx.Where("node_id = ?", nodeID)
	if lock {
		pubQuery = pubQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := pubQuery.Find(&publications).Error; err != nil {
		return nil, 0, err
	}
	now := time.Now().UTC()
	var expiredLeases int64
	for _, publication := range publications {
		if publication.LeaseToken == "" {
			continue
		}
		if !blockExpiredLease && !publication.LeaseUntil.After(now) {
			expiredLeases++
			continue
		}
		blockers["node_publication"]++
	}
	return blockers, expiredLeases, nil
}
