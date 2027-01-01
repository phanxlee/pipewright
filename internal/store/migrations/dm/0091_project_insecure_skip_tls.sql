-- Persist per-project HTTPS Git TLS certificate verification opt-out.
ALTER TABLE "PROJECTS" ADD "INSECURE_SKIP_TLS" BIGINT DEFAULT 0 NOT NULL;
