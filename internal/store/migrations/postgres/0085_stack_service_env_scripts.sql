-- Environment script paths selected from the deployment repository (JSON array of repo-relative paths).
ALTER TABLE stack_services ADD COLUMN env_script_paths TEXT COLLATE "C" NOT NULL DEFAULT '';
