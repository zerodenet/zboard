package datastore

import (
	"fmt"
	"time"

	"github.com/zerodenet/zboard/backend/internal/model"
	"github.com/zerodenet/zboard/backend/migrations"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type schemaMigration struct {
	Version   string    `gorm:"primaryKey;size:191"`
	AppliedAt time.Time `gorm:"not null"`
}

func (schemaMigration) TableName() string { return "schema_migrations" }

func IsSQLite(db *gorm.DB) bool {
	return db != nil && db.Dialector != nil && db.Dialector.Name() == DriverSQLite
}

// databaseModels is dependency-ordered for fresh schema creation and is also
// the authoritative logical table inventory used by cross-database migration.
func databaseModels() []interface{} {
	return []interface{}{
		&model.PluginAuthorization{}, &model.PluginData{}, &model.PluginMigration{},
		&model.AccountSubject{}, &model.AccountCleanupState{}, &model.User{}, &model.ExternalIdentity{}, &model.Installation{}, &model.SystemConfig{}, &model.Announcement{}, &model.AnnouncementRead{},
		&model.Plan{}, &model.PlanNodeGroup{}, &model.PlanSKU{}, &model.PlanSKUOperation{}, &model.Node{}, &model.NodeTrafficUsage{}, &model.NodeDeviceLoadCapability{}, &model.NodeDeviceLoadMinute{}, &model.NodeGroup{}, &model.ProtocolEndpoint{}, &model.ProtocolAccountingEndpoint{},
		&model.NodeGroupEndpoint{}, &model.Subscription{}, &model.SubscriptionMutation{}, &model.Order{}, &model.PaymentEvent{}, &model.WalletAccount{}, &model.WalletEntry{}, &model.PaymentAttempt{}, &model.PaymentReceipt{}, &model.OrderFunding{}, &model.WalletAdjustment{}, &model.WalletPayoutResult{}, &model.OrderValueBudget{}, &model.SubscriptionValueSettlement{}, &model.SubscriptionValueSettlementSource{}, &model.SubscriptionAutomaticRenewal{}, &model.AutomaticRenewalScan{}, &model.ConsumptionRefund{},
		&model.SubscriptionMember{}, &model.SubscriptionToken{}, &model.SubscriptionTemplate{},
		&model.SubscriptionRuleSet{}, &model.SubscriptionTemplateRuleSetBinding{}, &model.ProtocolCredential{},
		&model.FlowUsage{}, &model.TrafficRecord{}, &model.ProtocolEndpointUsageDaily{}, &model.ProtocolEndpointUsageCarryover{}, &model.ProtocolEndpointUsageReset{}, &model.AuditLog{}, &model.EmailTemplate{},
		&model.RegistrationEmailChallenge{}, &model.AccountRegistrationEvent{}, &model.Ticket{}, &model.TicketMessage{}, &model.UserAPIToken{},
		&model.StoredFile{}, &model.TicketAttachment{},
		&model.Task{}, &model.TaskItem{}, &model.MailDeliveryAttempt{}, &model.SubscriptionAlert{}, &model.SubscriptionAlertScan{}, &model.ProtocolDeployment{}, &model.QuotaEvent{},
		&model.NodeKernelState{}, &model.NodeOperation{}, &model.NodeRetirement{}, &model.ProviderAccount{}, &model.ManagedDNSRecord{},
		&model.ProviderOperation{}, &model.ManagedCertificate{}, &model.CertificateProtocolEndpoint{},
		&model.CertificateOperation{}, &model.NodeConfigPublish{}, &model.NodeProxyPool{}, &model.NodeProxyPoolBinding{}, &model.NetworkEntryFlowCursor{}, &model.NetworkEntryHour{}, &model.PortForward{}, &model.PortForwardFlowCursor{}, &model.PortForwardHour{},
	}
}

func runSQLiteMigrations(db *gorm.DB) error {
	if err := db.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		return fmt.Errorf("enable sqlite foreign keys: %w", err)
	}
	models := append([]interface{}{&schemaMigration{}}, databaseModels()...)
	if err := db.AutoMigrate(models...); err != nil {
		return fmt.Errorf("apply sqlite schema: %w", err)
	}
	for _, version := range []string{"0103_node_traffic_usage.up.sql", "0104_node_device_load.up.sql"} {
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: version, AppliedAt: time.Now().UTC()}).Error; err != nil {
			return err
		}
	}
	if err := db.Exec(`UPDATE subscriptions SET reset_quota_bytes = COALESCE(
		(SELECT traffic_bytes FROM orders WHERE orders.subscription_id = subscriptions.id
		 AND orders.status = 'paid' AND orders.order_type <> 'traffic_pack' AND orders.traffic_bytes > 0
		 ORDER BY orders.fulfilled_at DESC, orders.id DESC LIMIT 1),
		(SELECT traffic_bytes FROM plans WHERE plans.id = subscriptions.plan_id), 0)
		WHERE reset_quota_bytes = 0 AND reset_policy BETWEEN 1 AND 4`).Error; err != nil {
		return fmt.Errorf("backfill subscription reset quota: %w", err)
	}
	if err := ReconcileSubscriptionAccessSchema(db); err != nil {
		return err
	}
	if err := reconcileSQLiteOperationalTables(db); err != nil {
		return err
	}
	if err := reconcileOrderCatalogHistorySchema(db); err != nil {
		return err
	}
	if err := reconcileFlexibleCatalogGroupDeletionSchema(db); err != nil {
		return err
	}
	if err := reconcileUniversalEgressSchema(db); err != nil {
		return err
	}
	if err := reconcileNetworkEntryTrafficSchema(db); err != nil {
		return err
	}
	if err := reconcileUnifiedProtocolServicesSchema(db); err != nil {
		return err
	}
	if err := reconcileNodePullControlPlaneSchema(db); err != nil {
		return err
	}
	if err := reconcileNetworkHardDeleteSchema(db); err != nil {
		return err
	}
	if err := reconcileProtocolEndpointDeliverySchema(db); err != nil {
		return err
	}
	payload, err := migrations.Files.ReadFile("sqlite/0002_plugins.sql")
	if err != nil {
		return err
	}
	statements, err := splitMigrationStatements(string(payload))
	if err != nil {
		return err
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, statement := range statements {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0002_plugins.up.sql", AppliedAt: time.Now().UTC()}).Error
	}); err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0003_external_identities.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0004_plugin_governance.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, column := range []string{"SigningKey", "LocalTrust"} {
			if !tx.Migrator().HasColumn(&model.PluginInstallation{}, column) {
				if err := tx.Migrator().AddColumn(&model.PluginInstallation{}, column); err != nil {
					return err
				}
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0005_plugin_signing_key.up.sql", AppliedAt: time.Now().UTC()}).Error
	}); err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0006_node_proxy_pool_subscriptions.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	jobsSchema, err := migrations.Files.ReadFile("sqlite/0007_jobs.sql")
	if err != nil {
		return err
	}
	jobsStatements, err := splitMigrationStatements(string(jobsSchema))
	if err != nil {
		return err
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, statement := range jobsStatements {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0007_jobs.up.sql", AppliedAt: time.Now().UTC()}).Error
	}); err != nil {
		return err
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if !tx.Migrator().HasColumn("job_runs", "timeout_ms") {
			if err := tx.Exec("ALTER TABLE job_runs ADD COLUMN timeout_ms INTEGER NOT NULL DEFAULT 0").Error; err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0008_job_timeouts.up.sql", AppliedAt: time.Now().UTC()}).Error
	}); err != nil {
		return err
	}
	var retryMigrationApplied int64
	if err := db.Model(&schemaMigration{}).Where("version = ?", "0014_job_attempt_retries.up.sql").Count(&retryMigrationApplied).Error; err != nil {
		return err
	}
	if retryMigrationApplied == 0 {
		retrySchema, err := migrations.Files.ReadFile("sqlite/0014_job_attempt_retries.sql")
		if err != nil {
			return err
		}
		retryStatements, err := splitMigrationStatements(string(retrySchema))
		if err != nil {
			return err
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			for _, statement := range retryStatements {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return tx.Create(&schemaMigration{Version: "0014_job_attempt_retries.up.sql", AppliedAt: time.Now().UTC()}).Error
		}); err != nil {
			return err
		}
	}
	var planningMigrationApplied int64
	if err := db.Model(&schemaMigration{}).Where("version = ?", "0015_job_schedule_planning.up.sql").Count(&planningMigrationApplied).Error; err != nil {
		return err
	}
	if planningMigrationApplied == 0 {
		planningSchema, err := migrations.Files.ReadFile("sqlite/0015_job_schedule_planning.sql")
		if err != nil {
			return err
		}
		planningStatements, err := splitMigrationStatements(string(planningSchema))
		if err != nil {
			return err
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			for _, statement := range planningStatements {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return tx.Create(&schemaMigration{Version: "0015_job_schedule_planning.up.sql", AppliedAt: time.Now().UTC()}).Error
		}); err != nil {
			return err
		}
	}
	var endpointUsageMigrationApplied int64
	if err := db.Model(&schemaMigration{}).Where("version = ?", "0016_protocol_endpoint_usage_daily.up.sql").Count(&endpointUsageMigrationApplied).Error; err != nil {
		return err
	}
	if endpointUsageMigrationApplied == 0 {
		usageSchema, err := migrations.Files.ReadFile("sqlite/0016_protocol_endpoint_usage_daily.sql")
		if err != nil {
			return err
		}
		usageStatements, err := splitMigrationStatements(string(usageSchema))
		if err != nil {
			return err
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			for _, statement := range usageStatements {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return tx.Create(&schemaMigration{Version: "0016_protocol_endpoint_usage_daily.up.sql", AppliedAt: time.Now().UTC()}).Error
		}); err != nil {
			return err
		}
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, column := range []string{"EgressProtocol", "EgressConfig"} {
			if !tx.Migrator().HasColumn(&model.ProtocolEndpoint{}, column) {
				if err := tx.Migrator().AddColumn(&model.ProtocolEndpoint{}, column); err != nil {
					return err
				}
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0017_protocol_endpoint_egress.up.sql", AppliedAt: time.Now().UTC()}).Error
	}); err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0018_subscription_mutations.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0019_subscription_traffic_reset.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	menuSQL, err := migrations.Files.ReadFile("sqlite/0020_menus.sql")
	if err != nil {
		return err
	}
	menuStatements, err := splitMigrationStatements(string(menuSQL))
	if err != nil {
		return err
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, statement := range menuStatements {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0020_menus.up.sql", AppliedAt: time.Now().UTC()}).Error
	}); err != nil {
		return err
	}
	if !db.Migrator().HasColumn(&model.Order{}, "ChangeSnapshot") {
		payload, err := migrations.Files.ReadFile("sqlite/0021_order_change_snapshot.sql")
		if err != nil {
			return err
		}
		if err := db.Exec(string(payload)).Error; err != nil {
			return err
		}
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0021_order_change_snapshot.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	archiveSQL, err := migrations.Files.ReadFile("sqlite/0022_catalog_archive.sql")
	if err != nil {
		return err
	}
	archiveStatements, err := splitMigrationStatements(string(archiveSQL))
	if err != nil {
		return err
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		// Check both additive columns so an interrupted upgrade can resume.
		for index, table := range []string{"plans", "plan_skus"} {
			if !tx.Migrator().HasColumn(table, "archived_at") {
				if err := tx.Exec(archiveStatements[index]).Error; err != nil {
					return err
				}
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0022_catalog_archive.up.sql", AppliedAt: time.Now().UTC()}).Error
	}); err != nil {
		return err
	}

	if err := reconcileSQLiteSubscriptionLifecycle(db); err != nil {
		return err
	}
	if err := reconcileSQLiteTrafficHourly(db); err != nil {
		return err
	}
	// 0025 replaces only MySQL's privileged triggers. SQLite keeps its atomic
	// trigger implementation; record the engine-specific no-op for version parity.
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: trafficHourlyApplicationVersion, AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}

	const fixedQuotaVersion = "0026_fixed_quota_lifecycle.up.sql"
	var fixedQuotaApplied int64
	if err := db.Model(&schemaMigration{}).Where("version = ?", fixedQuotaVersion).Count(&fixedQuotaApplied).Error; err != nil {
		return err
	}
	if fixedQuotaApplied == 0 {
		payload, err := migrations.Files.ReadFile(fixedQuotaVersion)
		if err != nil {
			return err
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(string(payload)).Error; err != nil {
				return err
			}
			return tx.Create(&schemaMigration{Version: fixedQuotaVersion, AppliedAt: time.Now().UTC()}).Error
		}); err != nil {
			return err
		}
	}

	// The unified protocol_endpoints schema owns nullable node_id and deployment_mode.
	if !db.Migrator().HasColumn(&model.ProtocolEndpoint{}, "deployment_mode") {
		return fmt.Errorf("external forward schema is incomplete")
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0027_external_forward_entries.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0028_protocol_endpoint_usage_resets.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0029_subscription_alerts.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	record := schemaMigration{Version: preReleaseBaselineVersion, AppliedAt: time.Now().UTC()}
	if !db.Migrator().HasColumn(&model.ProtocolEndpoint{}, "listen_address") {
		return fmt.Errorf("protocol endpoint listen address schema is incomplete")
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0030_protocol_endpoint_listen_address.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&record).Error; err != nil {
		return fmt.Errorf("record sqlite schema version: %w", err)
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&schemaMigration{Version: "0031_files_and_ticket_attachments.up.sql", AppliedAt: time.Now().UTC()}).Error; err != nil {
		return err
	}
	return nil
}

// MigrationTables is the complete, dependency-ordered application data
// inventory. schema_migrations is deliberately omitted: the target database
// owns its own schema history.
func MigrationTables(db *gorm.DB) ([]string, error) {
	statements := databaseModels()
	tables := make([]string, 0, len(statements)+11)
	for _, statement := range statements {
		parsed := &gorm.Statement{DB: db}
		if err := parsed.Parse(statement); err != nil {
			return nil, fmt.Errorf("resolve migration table: %w", err)
		}
		tables = append(tables, parsed.Schema.Table)
	}
	tables = append(tables,
		"order_discount_redemptions", "traffic_record_meta_archives",
		"metering_report_receipts", "metering_usage_projection_pending", "traffic_diagnostic_materials", "credential_delivery_confirmations", "node_credential_delivery_states", "network_entry_delivery_confirmations", "closed_entitlements",
		"menu_revisions", "menu_nodes",
		"metering_identity_fences", "metering_cold_roots", "metering_cold_blocks", "metering_identity_profiles", "metering_cold_progress", "metering_ledger_targets", "metering_nonce_receipts", "metering_ledger_retention_progress", "metering_settlement_results", "metering_settlement_progress", "node_observation_mailboxes", "node_observation_gc_states", "flow_detail_retention_states", "runtime_metric_minutes", "flow_cursor_checkpoints", "flow_cursor_compaction_states",
		"job_execution_budget", "job_execution_groups", "job_dispatch_lanes", "job_runs", "job_attempts", "job_schedules",
		"plugin_installations", "plugin_versions", "plugin_operations", "plugin_host_leases",
		"subscription_flow_start_events", "fair_use_node_coverage", "fair_use_policies",
		"subscription_fair_use_states", "subscription_fair_use_events",
		"node_observation_intents", "node_observation_parts", "node_observation_states", "node_observation_material_budget", "node_observation_retirements", "node_observation_retirement_parts",
		"principal_statistics_state", "principal_statistics_pending", "principal_statistics_samples", "principal_statistics_hourly", "principal_statistics_minutes",
		"flow_start_statistics_state", "flow_start_statistics_pending", "flow_start_statistics_points", "flow_start_statistics_minutes",
		"zero_event_node_cursors", "principal_flow_node_generations", "principal_flow_observations",
		"principal_flow_currents", "principal_flow_scope_currents", "principal_flow_scope_observations",
	)
	return tables, nil
}

func reconcileSQLiteOperationalTables(db *gorm.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS subscription_flow_start_events (id INTEGER PRIMARY KEY AUTOINCREMENT, node_id INTEGER NOT NULL, core_instance_id TEXT NOT NULL DEFAULT '', event_id TEXT NOT NULL, sequence INTEGER NOT NULL DEFAULT 0, principal_key TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, subscription_id INTEGER NOT NULL DEFAULT 0, protocol_credential_id INTEGER NOT NULL DEFAULT 0, protocol_endpoint_id INTEGER NOT NULL DEFAULT 0, mapping_state TEXT NOT NULL DEFAULT 'unmapped', occurred_at DATETIME NOT NULL, received_at DATETIME NOT NULL, created_at DATETIME NOT NULL, UNIQUE(node_id, event_id))`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_flow_start_subscription_time ON subscription_flow_start_events(subscription_id, occurred_at)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_flow_start_subscription_node_time ON subscription_flow_start_events(subscription_id, node_id, occurred_at)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_flow_start_subscription_received ON subscription_flow_start_events(subscription_id, received_at)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_flow_start_subscription_node_received ON subscription_flow_start_events(subscription_id, node_id, received_at)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_flow_start_user_time ON subscription_flow_start_events(user_id, occurred_at)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_flow_start_received ON subscription_flow_start_events(received_at)`,
		`CREATE TABLE IF NOT EXISTS fair_use_node_coverage (node_id INTEGER PRIMARY KEY, core_instance_id TEXT NOT NULL DEFAULT '', last_sequence INTEGER NOT NULL DEFAULT 0, last_event_id TEXT NOT NULL DEFAULT '', continuous_since_at DATETIME NOT NULL, last_received_at DATETIME NOT NULL, last_event_occurred_at DATETIME NOT NULL, last_gap_from_sequence INTEGER NOT NULL DEFAULT 0, last_gap_to_sequence INTEGER NOT NULL DEFAULT 0, last_gap_at DATETIME, gap_count INTEGER NOT NULL DEFAULT 0, updated_at DATETIME NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_fair_use_node_coverage_received ON fair_use_node_coverage(last_received_at)`,
		`CREATE TABLE IF NOT EXISTS fair_use_policies (scope_type TEXT NOT NULL, scope_id INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 0, evaluation_interval_seconds INTEGER NOT NULL DEFAULT 60, connection_start_threshold INTEGER NOT NULL DEFAULT 120, connection_start_window_seconds INTEGER NOT NULL DEFAULT 60, connection_start_penalty INTEGER NOT NULL DEFAULT 10, working_node_threshold INTEGER NOT NULL DEFAULT 3, working_node_window_seconds INTEGER NOT NULL DEFAULT 300, working_node_penalty INTEGER NOT NULL DEFAULT 15, score_max INTEGER NOT NULL DEFAULT 100, recovery_per_interval INTEGER NOT NULL DEFAULT 8, warning_score INTEGER NOT NULL DEFAULT 30, violation_score INTEGER NOT NULL DEFAULT 60, enforcement_mode TEXT NOT NULL DEFAULT 'observe', restriction_duration_seconds INTEGER NOT NULL DEFAULT 3600, revision INTEGER NOT NULL DEFAULT 1, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL, PRIMARY KEY(scope_type, scope_id))`,
		`CREATE INDEX IF NOT EXISTS idx_fair_use_policy_enabled ON fair_use_policies(enabled)`,
		`CREATE TABLE IF NOT EXISTS subscription_fair_use_states (subscription_id INTEGER PRIMARY KEY, score INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT 'normal', current_active_flows INTEGER, connection_starts INTEGER NOT NULL DEFAULT 0, working_nodes INTEGER NOT NULL DEFAULT 0, telemetry_completeness TEXT NOT NULL DEFAULT 'unknown', last_evaluated_at DATETIME, last_complete_at DATETIME, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_fair_use_state ON subscription_fair_use_states(state)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_fair_use_evaluated ON subscription_fair_use_states(last_evaluated_at)`,
		`CREATE INDEX IF NOT EXISTS idx_subscriptions_fair_use_candidates ON subscriptions(status, end_at, id)`,
		`CREATE TABLE IF NOT EXISTS subscription_fair_use_events (id INTEGER PRIMARY KEY AUTOINCREMENT, subscription_id INTEGER NOT NULL, event_type TEXT NOT NULL, score_before INTEGER NOT NULL DEFAULT 0, score_after INTEGER NOT NULL DEFAULT 0, state_before TEXT NOT NULL DEFAULT 'normal', state_after TEXT NOT NULL DEFAULT 'normal', metrics_json TEXT NOT NULL, reason TEXT NOT NULL, occurred_at DATETIME NOT NULL, created_at DATETIME NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_fair_use_event_subscription_time ON subscription_fair_use_events(subscription_id, occurred_at)`,
		`CREATE INDEX IF NOT EXISTS idx_subscription_fair_use_event_type_time ON subscription_fair_use_events(event_type, occurred_at)`,
		`CREATE TABLE IF NOT EXISTS zero_event_node_cursors (node_id INTEGER PRIMARY KEY, core_instance_id TEXT NOT NULL DEFAULT '', sequence INTEGER NOT NULL DEFAULT 0, config_revision INTEGER NOT NULL DEFAULT 0, occurred_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS principal_flow_node_generations (node_id INTEGER PRIMARY KEY, core_instance_id TEXT NOT NULL, started_at DATETIME NOT NULL, closed_at DATETIME, updated_at DATETIME NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_generation_instance ON principal_flow_node_generations(core_instance_id)`,
		`CREATE TABLE IF NOT EXISTS principal_flow_observations (id INTEGER PRIMARY KEY AUTOINCREMENT, node_id INTEGER NOT NULL, core_instance_id TEXT NOT NULL, session_registry_revision INTEGER NOT NULL, event_id TEXT NOT NULL, sequence INTEGER NOT NULL DEFAULT 0, principal_key TEXT NOT NULL, user_id INTEGER NOT NULL DEFAULT 0, subscription_id INTEGER NOT NULL DEFAULT 0, protocol_credential_id INTEGER NOT NULL DEFAULT 0, protocol_endpoint_id INTEGER NOT NULL DEFAULT 0, active_flows INTEGER NOT NULL, observed_at DATETIME NOT NULL, created_at DATETIME NOT NULL, UNIQUE(node_id, event_id), UNIQUE(node_id, core_instance_id, session_registry_revision, principal_key))`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_observation_user_time ON principal_flow_observations(user_id, observed_at)`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_observation_subscription_time ON principal_flow_observations(subscription_id, observed_at)`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_observation_principal_time ON principal_flow_observations(node_id, principal_key, observed_at)`,
		`CREATE TABLE IF NOT EXISTS principal_flow_currents (node_id INTEGER NOT NULL, principal_key TEXT NOT NULL, core_instance_id TEXT NOT NULL, session_registry_revision INTEGER NOT NULL, user_id INTEGER NOT NULL DEFAULT 0, subscription_id INTEGER NOT NULL DEFAULT 0, protocol_credential_id INTEGER NOT NULL DEFAULT 0, protocol_endpoint_id INTEGER NOT NULL DEFAULT 0, active_flows INTEGER NOT NULL, observed_at DATETIME NOT NULL, updated_at DATETIME NOT NULL, PRIMARY KEY(node_id, principal_key))`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_current_user ON principal_flow_currents(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_current_subscription ON principal_flow_currents(subscription_id)`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_current_instance ON principal_flow_currents(node_id, core_instance_id)`,
		`CREATE TABLE IF NOT EXISTS principal_flow_scope_currents (scope_type TEXT NOT NULL, scope_id INTEGER NOT NULL, active_flows INTEGER NOT NULL, updated_at DATETIME NOT NULL, PRIMARY KEY(scope_type, scope_id))`,
		`CREATE TABLE IF NOT EXISTS principal_flow_scope_observations (id INTEGER PRIMARY KEY AUTOINCREMENT, scope_type TEXT NOT NULL, scope_id INTEGER NOT NULL, active_flows INTEGER NOT NULL, node_id INTEGER NOT NULL, core_instance_id TEXT NOT NULL DEFAULT '', session_registry_revision INTEGER NOT NULL DEFAULT 0, event_id TEXT NOT NULL, source TEXT NOT NULL DEFAULT 'lifecycle', observed_at DATETIME NOT NULL, created_at DATETIME NOT NULL, UNIQUE(scope_type, scope_id, event_id))`,
		`CREATE INDEX IF NOT EXISTS idx_principal_flow_scope_time ON principal_flow_scope_observations(scope_type, scope_id, observed_at)`,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("apply sqlite operational schema: %w", err)
		}
	}
	return nil
}
