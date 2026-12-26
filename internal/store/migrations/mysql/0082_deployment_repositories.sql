-- User-defined deployment repositories (separate from projects): repo metadata and app user.
CREATE TABLE deployment_repositories (
 id VARCHAR(64) NOT NULL,
 name VARCHAR(255) NOT NULL,
 repo_url VARCHAR(1024) NOT NULL,
 default_branch VARCHAR(255) NOT NULL DEFAULT '',
 credential_id VARCHAR(64) NOT NULL,
 app_user VARCHAR(64) NOT NULL,
 created_at VARCHAR(32) NOT NULL,
 updated_at VARCHAR(32) NOT NULL,
 PRIMARY KEY (id),
 FOREIGN KEY (credential_id) REFERENCES credentials (id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE INDEX idx_deployment_repositories_credential_id ON deployment_repositories (credential_id);
