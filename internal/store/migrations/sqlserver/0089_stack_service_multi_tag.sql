-- Multi-service independent TAG variables (TAG1/TAG2/...) and their persisted bindings.
ALTER TABLE [stack_services] ADD [multi_tag] BIGINT NOT NULL DEFAULT 0;
GO
ALTER TABLE [stack_services] ADD [tag_bindings] NVARCHAR(MAX) COLLATE Latin1_General_100_BIN2 NOT NULL DEFAULT N'[]';
