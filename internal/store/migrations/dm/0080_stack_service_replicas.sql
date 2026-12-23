-- Replica count used to replace {{ svc_replicas }} in Stack service templates.
ALTER TABLE "STACK_SERVICES" ADD "REPLICAS" VARCHAR(16 CHAR) DEFAULT '' NOT NULL;
