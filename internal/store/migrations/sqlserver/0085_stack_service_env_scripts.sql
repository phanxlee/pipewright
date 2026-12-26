-- Environment script paths selected from the deployment repository (JSON array of repo-relative paths).
ALTER TABLE [stack_services] ADD [env_script_paths] NVARCHAR(2048) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
