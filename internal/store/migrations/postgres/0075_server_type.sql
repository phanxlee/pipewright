-- Server type: vm | container | stack. Existing servers default to vm.
ALTER TABLE servers ADD COLUMN server_type TEXT COLLATE "C" NOT NULL DEFAULT 'vm';
