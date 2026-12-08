ALTER TABLE nodes ADD COLUMN control_pull_last_seen_at DATETIME(3) NULL AFTER connector_last_seen_at;
