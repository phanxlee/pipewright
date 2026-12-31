-- All registered hosts entered for a Stack server (JSON array; primary host remains in servers.host).
ALTER TABLE servers ADD COLUMN hosts TEXT COLLATE "C" NOT NULL DEFAULT '';
