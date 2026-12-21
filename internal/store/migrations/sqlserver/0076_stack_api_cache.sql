-- Stack-API cache: first-tab service/task payload per registered server, and swarm nodes
-- collected at server registration / refreshed when the Node tab is active.
CREATE TABLE [stack_api_services] (
 [server_id] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [server_ip] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [payload_json] NVARCHAR(MAX) NOT NULL,
 [collected_at] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL,
 PRIMARY KEY NONCLUSTERED ([server_id])
);
CREATE TABLE [stack_api_nodes] (
 [server_id] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [server_ip] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [node_id] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL,
 [node_ip] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'',
 [hostname] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'',
 [labels_json] NVARCHAR(MAX) NOT NULL,
 [status] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'',
 [availability] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'',
 [manager_status] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'',
 [engine_version] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'',
 [collected_at] NVARCHAR(64) COLLATE Latin1_General_100_BIN2 NOT NULL,
 PRIMARY KEY NONCLUSTERED ([server_id],[node_id])
);
