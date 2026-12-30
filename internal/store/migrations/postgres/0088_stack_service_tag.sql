-- Stack service deployment TAG source (manual value or latest pipeline check_image TAG).
ALTER TABLE stack_services ADD COLUMN tag_mode TEXT COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_value TEXT COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_app_id TEXT COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_app_label TEXT COLLATE "C" NOT NULL DEFAULT '';
