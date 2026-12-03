CREATE TABLE IF NOT EXISTS plan_node_groups (
  plan_id BIGINT UNSIGNED NOT NULL,
  node_group_id BIGINT UNSIGNED NOT NULL,
  PRIMARY KEY (plan_id, node_group_id),
  KEY idx_plan_node_groups_group (node_group_id)
) ENGINE=InnoDB;
