CREATE TABLE IF NOT EXISTS `network_entry_flow_cursors` (
  `id` varchar(64) NOT NULL,
  `bytes_up` bigint NOT NULL,
  `bytes_down` bigint NOT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS `network_entry_hours` (
  `network_entry_id` bigint unsigned NOT NULL,
  `hour` bigint NOT NULL,
  `bytes_up` bigint NOT NULL,
  `bytes_down` bigint NOT NULL,
  PRIMARY KEY (`network_entry_id`, `hour`),
  KEY `idx_network_entry_hour` (`hour`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
