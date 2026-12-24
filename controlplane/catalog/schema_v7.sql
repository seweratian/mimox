-- The catalog's schema 7. SQLite keeps this text, and a catalog migrated
-- from schema 6 ends up with the same (TestMigratedSchemaIsTheNewSchema).

CREATE TABLE "profiles" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "kind" TEXT NOT NULL, "name" TEXT NOT NULL, "url" TEXT NULL, "user_agent" TEXT NULL, "update_interval_min" INTEGER NULL, "auto_update" INTEGER NOT NULL DEFAULT 1 CHECK ("auto_update" IN (0, 1)), "use_proxy_update" INTEGER NOT NULL DEFAULT 0 CHECK ("use_proxy_update" IN (0, 1)), "last_updated_at" INTEGER NULL, "last_error" TEXT NULL, "source_format" TEXT NULL, "raw_rel_path" TEXT NULL, "base_extra_json" TEXT NOT NULL DEFAULT '{}', "info_upload" INTEGER NULL, "info_download" INTEGER NULL, "info_total" INTEGER NULL, "info_expire" INTEGER NULL, "web_page_url" TEXT NULL, "rule_source" TEXT NULL, "primary_group" TEXT NULL, "sort_order" INTEGER NOT NULL DEFAULT 0, "solo_node" INTEGER NULL);

CREATE TABLE "nodes" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "owner_profile" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "source" TEXT NOT NULL, "type" TEXT NOT NULL, "upstream_name" TEXT NOT NULL, "upstream_id" TEXT NULL, "fp_full" TEXT NOT NULL, "fp_core" TEXT NOT NULL, "mihomo_spec" TEXT NULL, "xray_outbound" TEXT NULL, "engine" TEXT NOT NULL DEFAULT 'mihomo', "user_patch" TEXT NULL, "remark" TEXT NULL, "favorite" INTEGER NOT NULL DEFAULT 0 CHECK ("favorite" IN (0, 1)), "hidden" INTEGER NOT NULL DEFAULT 0 CHECK ("hidden" IN (0, 1)), "stale" INTEGER NOT NULL DEFAULT 0 CHECK ("stale" IN (0, 1)), "needs_review" INTEGER NOT NULL DEFAULT 0 CHECK ("needs_review" IN (0, 1)), "sort_order" INTEGER NOT NULL DEFAULT 0);

CREATE TABLE "groups" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "source" TEXT NOT NULL, "name" TEXT NOT NULL, "spec_json" TEXT NOT NULL, "members_json" TEXT NOT NULL, "hidden" INTEGER NOT NULL DEFAULT 0 CHECK ("hidden" IN (0, 1)), "sort_order" INTEGER NOT NULL DEFAULT 0);

CREATE TABLE "group_additions" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "group_name" TEXT NOT NULL, "member" TEXT NOT NULL, "position" TEXT NOT NULL DEFAULT 'tail', "orphaned" INTEGER NOT NULL DEFAULT 0 CHECK ("orphaned" IN (0, 1)));

CREATE TABLE "selections" ("profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "group_name" TEXT NOT NULL, "member" TEXT NOT NULL, "fixed" INTEGER NOT NULL DEFAULT 0 CHECK ("fixed" IN (0, 1)), PRIMARY KEY ("profile_id", "group_name"));

CREATE TABLE "rules" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE CASCADE, "source" TEXT NOT NULL, "position" TEXT NOT NULL, "sort_order" INTEGER NOT NULL, "raw" TEXT NOT NULL, "enabled" INTEGER NOT NULL DEFAULT 1 CHECK ("enabled" IN (0, 1)));

CREATE TABLE "providers" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE CASCADE, "kind" TEXT NOT NULL, "name" TEXT NOT NULL, "spec_json" TEXT NOT NULL, "source" TEXT NOT NULL);

CREATE TABLE "overrides" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "name" TEXT NOT NULL, "scope" TEXT NOT NULL, "profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE CASCADE, "kind" TEXT NOT NULL, "content" TEXT NOT NULL, "enabled" INTEGER NOT NULL DEFAULT 1 CHECK ("enabled" IN (0, 1)), "priority" INTEGER NOT NULL DEFAULT 0);

CREATE TABLE "borrow_group_map" ("profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "source_profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "group_name" TEXT NOT NULL, "mode" TEXT NOT NULL, "member_ids_json" TEXT NULL, "user_set" INTEGER NOT NULL DEFAULT 0 CHECK ("user_set" IN (0, 1)), PRIMARY KEY ("profile_id", "group_name"));

CREATE TABLE "library_picks" ("node_id" INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE, "sort_order" INTEGER NOT NULL DEFAULT 0, PRIMARY KEY ("node_id"));

CREATE TABLE "proxifier_rules" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "name" TEXT NOT NULL DEFAULT '', "match_kind" TEXT NOT NULL, "pattern" TEXT NOT NULL, "children" INTEGER NOT NULL DEFAULT 0 CHECK ("children" IN (0, 1)), "action" TEXT NOT NULL, "target_profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE SET NULL, "target_group" TEXT NULL, "enabled" INTEGER NOT NULL DEFAULT 1 CHECK ("enabled" IN (0, 1)), "sort_order" INTEGER NOT NULL DEFAULT 0);

CREATE TABLE mimox_control_meta (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    catalog_epoch INTEGER NOT NULL CHECK (catalog_epoch >= 0)
);

INSERT INTO mimox_control_meta VALUES (1, 0);

CREATE TABLE mimox_source_refresh (
    profile_id INTEGER PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
    refresh_seq INTEGER NOT NULL CHECK (refresh_seq > 0)
);

CREATE TABLE mimox_refresh_status (
    profile_id INTEGER PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
    last_attempt_at INTEGER NOT NULL,
    pending_deployment TEXT
);
