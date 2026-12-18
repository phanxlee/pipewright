-- Server type: vm | container | stack. Existing servers default to vm.
ALTER TABLE [servers] ADD [server_type] NVARCHAR(16) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'vm';
