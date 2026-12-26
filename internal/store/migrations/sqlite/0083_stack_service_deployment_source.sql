-- Stack service deployment source repository, template read metadata and selected script paths.
ALTER TABLE stack_services ADD COLUMN deploy_repo_id TEXT NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN template_mode TEXT NOT NULL DEFAULT 'input';
ALTER TABLE stack_services ADD COLUMN template_path TEXT NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN template_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE stack_services ADD COLUMN script_paths TEXT NOT NULL DEFAULT '';
