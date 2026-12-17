-- Explicit trigger tag (manual input or parsed tag/release webhook); never backfilled from branch names.
ALTER TABLE pipeline_runs ADD COLUMN trigger_tag VARCHAR(255) NOT NULL DEFAULT '';
