-- Application user on registered server (used to locate stack scripts under /home/<user>/stack/...).
ALTER TABLE [servers] ADD [app_user] NVARCHAR(128) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
