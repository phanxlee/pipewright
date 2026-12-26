-- User-defined deployment repositories (separate from projects): repo metadata and app user.
CREATE TABLE deployment_repositories (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 repo_url TEXT NOT NULL,
 default_branch TEXT NOT NULL DEFAULT '',
 credential_id TEXT NOT NULL,
 app_user TEXT NOT NULL,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 FOREIGN KEY (credential_id) REFERENCES credentials (id) ON DELETE RESTRICT
);
CREATE INDEX IF NOT EXISTS idx_deployment_repositories_credential_id ON deployment_repositories (credential_id);
