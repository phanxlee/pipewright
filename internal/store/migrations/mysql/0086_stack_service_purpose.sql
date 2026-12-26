-- Optional Stack purpose description shown in the Stack services list.
ALTER TABLE stack_services ADD COLUMN purpose VARCHAR(255) NOT NULL DEFAULT '';
