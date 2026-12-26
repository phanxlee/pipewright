-- Optional Stack purpose description shown in the Stack services list.
ALTER TABLE stack_services ADD COLUMN purpose TEXT COLLATE "C" NOT NULL DEFAULT '';
