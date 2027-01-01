-- Persist per-project HTTPS Git TLS certificate verification opt-out.
ALTER TABLE [projects] ADD [insecure_skip_tls] BIGINT NOT NULL DEFAULT 0;
