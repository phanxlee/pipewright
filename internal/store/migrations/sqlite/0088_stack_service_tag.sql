-- Stack service deployment TAG source (manual value or latest pipeline check_image TAG).
ALTER TABLE stack_services ADD COLUMN tag_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_value TEXT NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_app_id TEXT NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_app_label TEXT NOT NULL DEFAULT '';
