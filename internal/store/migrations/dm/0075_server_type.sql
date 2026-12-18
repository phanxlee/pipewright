-- Server type: vm | container | stack. Existing servers default to vm.
ALTER TABLE "SERVERS" ADD "SERVER_TYPE" VARCHAR(16 CHAR) DEFAULT 'vm' NOT NULL;
