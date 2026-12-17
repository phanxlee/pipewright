-- Business-project ownership for applications assigned directly to a business project.
ALTER TABLE [workspace_applications] ADD [business_project_id] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NULL;
