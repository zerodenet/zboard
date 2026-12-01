ALTER TABLE nodes
  DROP INDEX idx_nodes_ssh_jump_node_id,
  DROP COLUMN ssh_jump_node_id;
