-- Explicit trigger tag (manual input or parsed tag/release webhook); never backfilled from branch names.
ALTER TABLE "PIPELINE_RUNS" ADD "TRIGGER_TAG" VARCHAR(255 CHAR) DEFAULT '' NOT NULL;
