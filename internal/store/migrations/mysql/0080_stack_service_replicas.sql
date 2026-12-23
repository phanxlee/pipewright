-- Replica count used to replace {{ svc_replicas }} in Stack service templates.
ALTER TABLE stack_services ADD COLUMN replicas VARCHAR(16) NOT NULL DEFAULT '';
