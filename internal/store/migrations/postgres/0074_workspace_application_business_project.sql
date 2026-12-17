-- Business-project ownership for applications assigned directly to a business project.
ALTER TABLE workspace_applications ADD COLUMN business_project_id TEXT COLLATE "C" NULL;
