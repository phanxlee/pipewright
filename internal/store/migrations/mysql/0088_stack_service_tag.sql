-- Stack service deployment TAG source (manual value or latest pipeline check_image TAG).
ALTER TABLE stack_services ADD COLUMN tag_mode VARCHAR(16) NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_value VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_app_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN tag_app_label VARCHAR(255) NOT NULL DEFAULT '';
