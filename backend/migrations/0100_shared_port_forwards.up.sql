CREATE TABLE IF NOT EXISTS port_forwards (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  node_id BIGINT UNSIGNED NOT NULL,
  listen_address VARCHAR(64) NOT NULL,
  port BIGINT NOT NULL,
  target_address VARCHAR(253) NOT NULL,
  target_port BIGINT NOT NULL,
  enabled BOOLEAN NOT NULL,
  created_at DATETIME(3),
  UNIQUE KEY idx_port_forward_listener (node_id, port)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS port_forward_flow_cursors (
  id VARCHAR(64) NOT NULL PRIMARY KEY,
  bytes_up BIGINT NOT NULL,
  bytes_down BIGINT NOT NULL
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS port_forward_hours (
  port_forward_id BIGINT UNSIGNED NOT NULL,
  hour BIGINT NOT NULL,
  bytes_up BIGINT NOT NULL,
  bytes_down BIGINT NOT NULL,
  PRIMARY KEY (port_forward_id, hour),
  KEY idx_port_forward_hour (hour)
) ENGINE=InnoDB;
