-- User-defined Stack services: template, target stack server, script package and deploy script choice.
CREATE TABLE stack_services (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 template TEXT NOT NULL,
 server_id TEXT NOT NULL,
 script_package TEXT NOT NULL,
 deploy_script TEXT NOT NULL,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
