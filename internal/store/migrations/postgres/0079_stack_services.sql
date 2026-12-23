-- User-defined Stack services: template, target stack server, script package and deploy script choice.
CREATE TABLE stack_services (
 id TEXT COLLATE "C" PRIMARY KEY,
 name TEXT COLLATE "C" NOT NULL,
 template TEXT NOT NULL,
 server_id TEXT COLLATE "C" NOT NULL,
 script_package TEXT COLLATE "C" NOT NULL,
 deploy_script TEXT COLLATE "C" NOT NULL,
 created_at TEXT COLLATE "C" NOT NULL,
 updated_at TEXT COLLATE "C" NOT NULL
);
