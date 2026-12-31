-- All registered hosts entered for a Stack server (JSON array; primary host remains in servers.host).
ALTER TABLE "SERVERS" ADD "HOSTS" VARCHAR(2048 CHAR) DEFAULT '' NOT NULL;
