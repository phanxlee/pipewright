-- Environment script paths selected from the deployment repository (JSON array of repo-relative paths).
ALTER TABLE "STACK_SERVICES" ADD "ENV_SCRIPT_PATHS" VARCHAR(2048 CHAR) DEFAULT '' NOT NULL;
