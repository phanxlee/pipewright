-- Application user on registered server (used to locate stack scripts under /home/<user>/stack/...).
ALTER TABLE "SERVERS" ADD "APP_USER" VARCHAR(128 CHAR) DEFAULT '' NOT NULL;
