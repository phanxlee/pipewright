-- Multi-service independent TAG variables (TAG1/TAG2/...) and their persisted bindings.
ALTER TABLE stack_services ADD COLUMN multi_tag BIGINT NOT NULL DEFAULT 0;
ALTER TABLE stack_services ADD COLUMN tag_bindings TEXT COLLATE "C" NOT NULL DEFAULT '[]';
