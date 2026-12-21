-- Application user on registered server (used to locate stack scripts under /home/<user>/stack/...).
ALTER TABLE servers ADD COLUMN app_user TEXT NOT NULL DEFAULT '';
