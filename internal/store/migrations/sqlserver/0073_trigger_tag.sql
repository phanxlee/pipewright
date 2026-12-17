-- Explicit trigger tag (manual input or parsed tag/release webhook); never backfilled from branch names.
ALTER TABLE [pipeline_runs] ADD [trigger_tag] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
