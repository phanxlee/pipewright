-- Multi-service independent TAG variables (TAG1/TAG2/...) and their persisted bindings.
ALTER TABLE "STACK_SERVICES" ADD "MULTI_TAG" BIGINT DEFAULT 0 NOT NULL;
-- pipewright:statement
ALTER TABLE "STACK_SERVICES" ADD "TAG_BINDINGS" CLOB DEFAULT '[]' NOT NULL;
