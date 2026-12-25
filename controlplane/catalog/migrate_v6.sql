-- Schema 6 to 7. The control tables were already created by 3.0.x; the
-- catalogs of the client before it do not have them.
CREATE TABLE IF NOT EXISTS mimox_control_meta (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    catalog_epoch INTEGER NOT NULL CHECK (catalog_epoch >= 0)
);
INSERT OR IGNORE INTO mimox_control_meta VALUES (1, 0);
CREATE TABLE IF NOT EXISTS mimox_source_refresh (
    profile_id INTEGER PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
    refresh_seq INTEGER NOT NULL CHECK (refresh_seq > 0)
);
CREATE TABLE IF NOT EXISTS mimox_refresh_status (
    profile_id INTEGER PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
    last_attempt_at INTEGER NOT NULL,
    pending_deployment TEXT
);
DROP TABLE IF EXISTS mimox_selection_versions;

UPDATE proxifier_rules SET enabled=0, action=CASE action WHEN 'force_group' THEN 'follow_rules' ELSE action END
    WHERE action='force_group' OR protocols<>'tcp,udp';
ALTER TABLE proxifier_rules DROP COLUMN protocols;
ALTER TABLE proxifier_rules DROP COLUMN target_profile_id;
ALTER TABLE proxifier_rules DROP COLUMN target_group;

ALTER TABLE profiles DROP COLUMN web_page_url;
ALTER TABLE profiles DROP COLUMN is_active;
ALTER TABLE nodes DROP COLUMN source_raw;
ALTER TABLE nodes DROP COLUMN caps;
ALTER TABLE nodes DROP COLUMN last_delay_ms;
ALTER TABLE nodes DROP COLUMN last_tested_at;
ALTER TABLE providers DROP COLUMN cache_rel_path;
DROP TABLE applied_configs;
