DROP FUNCTION IF EXISTS queue_dispatch_candidates();
DROP POLICY IF EXISTS queue_dispatch_list ON queues;
DROP FUNCTION IF EXISTS queue_entry_tenant(UUID, UUID);
DROP TABLE IF EXISTS queue_entries;
