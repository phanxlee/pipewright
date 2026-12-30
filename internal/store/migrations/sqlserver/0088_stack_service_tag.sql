-- Stack service deployment TAG source (manual value or latest pipeline check_image TAG).
ALTER TABLE [stack_services] ADD [tag_mode] NVARCHAR(16) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
GO
ALTER TABLE [stack_services] ADD [tag_value] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
GO
ALTER TABLE [stack_services] ADD [tag_app_id] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
GO
ALTER TABLE [stack_services] ADD [tag_app_label] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
