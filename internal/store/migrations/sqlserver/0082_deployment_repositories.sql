-- User-defined deployment repositories (separate from projects): repo metadata and app user.
CREATE TABLE [deployment_repositories] (
 [id] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [name] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [repo_url] NVARCHAR(1024) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [default_branch] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'',
 [credential_id] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [app_user] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [created_at] NVARCHAR(32) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [updated_at] NVARCHAR(32) COLLATE Latin1_General_100_BIN2 NOT NULL,
 PRIMARY KEY NONCLUSTERED ([id]),
 FOREIGN KEY ([credential_id]) REFERENCES [credentials] ([id]) ON DELETE NO ACTION
);
GO
CREATE NONCLUSTERED INDEX [idx_deployment_repositories_credential_id] ON [deployment_repositories] ([credential_id]);
