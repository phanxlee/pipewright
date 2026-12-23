-- Replica count used to replace {{ svc_replicas }} in Stack service templates.
ALTER TABLE [stack_services] ADD [replicas] NVARCHAR(16) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
