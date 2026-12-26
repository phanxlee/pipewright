-- Stack service deployment source repository, template read metadata and selected script paths.
ALTER TABLE stack_services ADD COLUMN deploy_repo_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN template_mode VARCHAR(16) NOT NULL DEFAULT 'input';
ALTER TABLE stack_services ADD COLUMN template_path VARCHAR(512) NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN template_commit VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN script_paths VARCHAR(1024) NOT NULL DEFAULT '';
