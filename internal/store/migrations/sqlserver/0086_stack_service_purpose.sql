-- Optional Stack purpose description shown in the Stack services list.
ALTER TABLE [stack_services] ADD [purpose] NVARCHAR(255) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'';
