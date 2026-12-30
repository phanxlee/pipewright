-- Multi-service independent TAG variables (TAG1/TAG2/...) and their persisted bindings.
ALTER TABLE stack_services ADD COLUMN multi_tag TINYINT NOT NULL DEFAULT 0;
ALTER TABLE stack_services ADD COLUMN tag_bindings LONGTEXT NOT NULL DEFAULT ('[]');
