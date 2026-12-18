-- Server type: vm | container | stack. Existing servers default to vm.
ALTER TABLE servers ADD COLUMN server_type VARCHAR(16) NOT NULL DEFAULT 'vm';
