ALTER TABLE nodes
  ADD COLUMN ssh_jump_node_id BIGINT UNSIGNED NULL,
  ADD INDEX idx_nodes_ssh_jump_node_id (ssh_jump_node_id);
