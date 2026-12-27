-- Default visibility of a stack-type server on the Stack-API page.
ALTER TABLE "SERVERS" ADD "SHOW_IN_STACK_API" BIGINT DEFAULT 0 NOT NULL;
