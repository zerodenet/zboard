CREATE TABLE IF NOT EXISTS protocol_endpoint_usage_carryover (
  protocol_endpoint_id BIGINT UNSIGNED NOT NULL,
  used_bytes BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (protocol_endpoint_id)
) ENGINE=InnoDB;
