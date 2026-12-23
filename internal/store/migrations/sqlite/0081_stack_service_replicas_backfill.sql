-- Backfill Stack services created before the replicas field: default replica count is 1.
UPDATE stack_services SET replicas = '1' WHERE replicas IS NULL OR replicas = '';
