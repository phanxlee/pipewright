-- Stack service deployment source repository, template read metadata and selected script paths.
ALTER TABLE [stack_services] ADD [deploy_repo_id] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
GO
ALTER TABLE [stack_services] ADD [template_mode] NVARCHAR(16) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'input';
GO
ALTER TABLE [stack_services] ADD [template_path] NVARCHAR(512) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
GO
ALTER TABLE [stack_services] ADD [template_commit] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
GO
ALTER TABLE [stack_services] ADD [script_paths] NVARCHAR(1024) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
