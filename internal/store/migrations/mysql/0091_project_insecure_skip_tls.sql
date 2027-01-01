-- Persist per-project HTTPS Git TLS certificate verification opt-out.
ALTER TABLE projects ADD COLUMN insecure_skip_tls TINYINT NOT NULL DEFAULT 0;
