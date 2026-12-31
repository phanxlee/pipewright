-- All registered hosts entered for a Stack server (JSON array; primary host remains in servers.host).
ALTER TABLE servers ADD COLUMN hosts VARCHAR(2048) NOT NULL DEFAULT '';
