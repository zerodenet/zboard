CREATE TABLE IF NOT EXISTS node_device_load_capabilities (
  node_id BIGINT UNSIGNED NOT NULL,
  asset_tag VARCHAR(64) NOT NULL,
  binary_sha256 VARCHAR(64) NOT NULL,
  checked_at DATETIME(3) NOT NULL,
  supported BOOLEAN NOT NULL,
  PRIMARY KEY (node_id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS node_device_load_minutes (
  node_id BIGINT UNSIGNED NOT NULL,
  asset_tag VARCHAR(64) NOT NULL,
  minute BIGINT NOT NULL,
  sampled_at_ms BIGINT NOT NULL,
  payload MEDIUMBLOB NOT NULL,
  PRIMARY KEY (node_id, asset_tag, minute),
  KEY idx_device_load_expiry (minute)
) ENGINE=InnoDB;
