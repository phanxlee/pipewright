-- Default visibility of a stack-type server on the Stack-API page.
ALTER TABLE servers ADD COLUMN show_in_stack_api INTEGER NOT NULL DEFAULT 0;
