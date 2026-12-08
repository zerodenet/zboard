-- Unified Protocol Service Model: consolidate network_entries into protocol_endpoints
-- and node_group_network_entries into node_group_endpoints.
-- Executed via datastore.reconcileUnifiedProtocolServicesSchema for cross-DB idempotency.
ALTER TABLE `protocol_endpoints`
  MODIFY COLUMN `node_id` bigint unsigned NULL,
  ADD COLUMN `service_kind` varchar(16) NOT NULL DEFAULT 'listener',
  ADD COLUMN `deployment_mode` varchar(16) NOT NULL DEFAULT 'managed',
  ADD COLUMN `forward_network` varchar(16) NOT NULL DEFAULT '',
  ADD COLUMN `forward_path_config` text NULL,
  ADD COLUMN `delivery_required` tinyint(1) NOT NULL DEFAULT 0,
  ADD COLUMN `revision` bigint unsigned NOT NULL DEFAULT 1,
  ADD COLUMN `legacy_entry_id` bigint unsigned NULL,
  ADD INDEX `idx_protocol_endpoints_service_kind` (`service_kind`),
  ADD UNIQUE INDEX `ux_protocol_endpoints_legacy_entry_id` (`legacy_entry_id`);
