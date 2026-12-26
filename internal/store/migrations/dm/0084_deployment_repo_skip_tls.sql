-- Deployment repository option: skip TLS certificate verification for HTTPS Git connections.
ALTER TABLE "DEPLOYMENT_REPOSITORIES" ADD "INSECURE_SKIP_TLS" BIGINT DEFAULT 0 NOT NULL;
