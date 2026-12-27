-- Default visibility of a stack-type server on the Stack-API page.
ALTER TABLE [servers] ADD [show_in_stack_api] BIGINT NOT NULL DEFAULT 0;
