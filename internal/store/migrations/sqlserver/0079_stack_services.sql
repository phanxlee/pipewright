-- User-defined Stack services: template, target stack server, script package and deploy script choice.
CREATE TABLE [stack_services] (
 [id] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [name] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [template] NVARCHAR(MAX) NOT NULL,
 [server_id] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [script_package] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [deploy_script] NVARCHAR(32) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [created_at] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [updated_at] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL,
 PRIMARY KEY NONCLUSTERED ([id])
);
