-- Replica count used to replace {{ svc_replicas }} in Stack service templates.
ALTER TABLE stack_services ADD COLUMN replicas TEXT COLLATE "C" NOT NULL DEFAULT '';
