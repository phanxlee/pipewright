-- Deployment repository option: skip TLS certificate verification for HTTPS Git connections.
ALTER TABLE deployment_repositories ADD COLUMN insecure_skip_tls INTEGER NOT NULL DEFAULT 0;
