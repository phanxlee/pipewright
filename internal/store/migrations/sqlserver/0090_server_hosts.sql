-- All registered hosts entered for a Stack server (JSON array; primary host remains in servers.host).
ALTER TABLE [servers] ADD [hosts] NVARCHAR(2048) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
