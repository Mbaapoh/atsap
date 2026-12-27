-- pbx-queues task 3.2 (design D4, D5; LLD-03 §3.3.1 item 5): one row per
-- caller in a queue, from join to its end. The callback columns, the
-- callback states, origin 'api' and the one-callback index are
-- pbx-queue-callback's and come with it (design D3: no column without
-- behaviour). The CHECKs are a backstop for NextEntryState (pbx/domain):
-- every store change is also conditional on the current state.
--
-- call_id is telephony's call; it is not a foreign key (D-20: no
-- cross-context table access). routing_hops is the D4/D5 loop guard: the
-- queues the call passed through before this entry; a join at 5 is
-- refused, so a stored entry carries at most 4. A queue delete is refused
-- while it has an open entry (design D3), so the cascade only removes
-- ended rows; reporting reads queue_events, not this table.
CREATE TABLE IF NOT EXISTS queue_entries (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    queue_id UUID NOT NULL,
    call_id UUID NOT NULL,
    status VARCHAR(16) NOT NULL,
    priority SMALLINT NOT NULL DEFAULT 0,
    entered_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    caller_number VARCHAR(32) NOT NULL DEFAULT '',
    dialled_number VARCHAR(32) NOT NULL DEFAULT '',
    routing_hops SMALLINT NOT NULL DEFAULT 0,
    offer_id UUID,
    offered_count INT NOT NULL DEFAULT 0,
    last_offer_at TIMESTAMPTZ,
    -- The agents of the latest offer (one, or several for ring_all), kept
    -- after a miss for the retry rule (PlanDispatch). An array cannot carry
    -- a foreign key; the ids are only compared with the queue's members.
    last_offered_to UUID[] NOT NULL DEFAULT '{}',
    agent_principal_id UUID,
    connected_at TIMESTAMPTZ,
    ended_at TIMESTAMPTZ,
    end_reason VARCHAR(32),
    overflow_destination JSONB,
    last_announced_at TIMESTAMPTZ,
    last_periodic_at TIMESTAMPTZ,
    version BIGINT NOT NULL DEFAULT 0,
    CONSTRAINT queue_entries_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT queue_entries_queue_fkey FOREIGN KEY (tenant_id, queue_id)
        REFERENCES queues (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT queue_entries_agent_fkey FOREIGN KEY (tenant_id, agent_principal_id)
        REFERENCES agents (tenant_id, principal_id) ON DELETE SET NULL (agent_principal_id),
    CONSTRAINT queue_entries_status_check
        CHECK (status IN ('waiting', 'offered', 'connected', 'abandoned', 'overflowed', 'completed')),
    CONSTRAINT queue_entries_priority_check CHECK (priority BETWEEN 0 AND 9),
    CONSTRAINT queue_entries_routing_hops_check CHECK (routing_hops BETWEEN 0 AND 4),
    CONSTRAINT queue_entries_offered_count_check CHECK (offered_count >= 0),
    CONSTRAINT queue_entries_version_check CHECK (version >= 0),
    -- An offered entry has its offer; a connected or completed one was
    -- connected; an entry is ended, with a reason, exactly when terminal.
    CONSTRAINT queue_entries_offer_check CHECK (status <> 'offered' OR offer_id IS NOT NULL),
    CONSTRAINT queue_entries_last_offered_to_check
        CHECK (cardinality(last_offered_to) <= 500 AND array_position(last_offered_to, NULL) IS NULL),
    CONSTRAINT queue_entries_connected_check
        CHECK (status NOT IN ('connected', 'completed') OR connected_at IS NOT NULL),
    CONSTRAINT queue_entries_ended_check
        CHECK ((status IN ('abandoned', 'overflowed', 'completed')) = (ended_at IS NOT NULL)),
    CONSTRAINT queue_entries_end_reason_check
        CHECK ((status IN ('abandoned', 'overflowed', 'completed')) = (end_reason IS NOT NULL))
);
-- One live entry per call (a second join is overflow, design D5).
CREATE UNIQUE INDEX IF NOT EXISTS queue_entries_live_call ON queue_entries (tenant_id, call_id)
    WHERE status IN ('waiting', 'offered', 'connected');
-- The dispatcher's plan order (LLD-03 §3.3.1 item 7). Its predicate is
-- OpenEntries' (every non-terminal entry: the plan skips offered entries,
-- and recovery and the waiting count need connected ones too), so that
-- read and the delete guard's count are served by it; claims go by id.
CREATE INDEX IF NOT EXISTS queue_entries_dispatch ON queue_entries (tenant_id, queue_id, priority DESC, entered_at)
    WHERE status IN ('waiting', 'offered', 'connected');
-- Answered, Missed and the sweeper find the entry by its offer.
CREATE INDEX IF NOT EXISTS queue_entries_offer ON queue_entries (tenant_id, offer_id)
    WHERE status = 'offered';
-- The agent foreign key's ON DELETE action.
CREATE INDEX IF NOT EXISTS queue_entries_agent ON queue_entries (tenant_id, agent_principal_id)
    WHERE agent_principal_id IS NOT NULL;
-- pbx-queues task 4.3: the expected-wait samples, the queue's last 20
-- completed entries of the last hour, read on the dispatcher's tick
-- (design D6). Added before 0034 was first deployed (the rig is at
-- schema 33).
CREATE INDEX IF NOT EXISTS queue_entries_completed ON queue_entries (tenant_id, queue_id, ended_at DESC)
    WHERE status = 'completed';
ALTER TABLE queue_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE queue_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_queue_entries ON queue_entries
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON queue_entries TO atsapbx_app;

-- pbx-queues task 3.4: QueueOutcome names no tenant (LLD-01 §23.1), so
-- pbx-core finds an entry's tenant by its id, or by an offer that is still
-- ringing or connected, through one flag-gated read (D-101, the 0016
-- pattern): a SELECT-only policy that applies only while
-- app.queue_entry_locate is 'on', set by this function alone for its one
-- query and cleared before it returns. It returns a tenant id and nothing
-- else; the outcome then runs under that tenant's RLS. Added before 0034
-- was first deployed (the rig is at schema 33).
CREATE INDEX IF NOT EXISTS queue_entries_offer_locate ON queue_entries (offer_id)
    WHERE status IN ('offered', 'connected');
CREATE POLICY queue_entry_locate ON queue_entries
    FOR SELECT USING (current_setting('app.queue_entry_locate', true) = 'on');

CREATE FUNCTION queue_entry_tenant(p_entry UUID, p_offer UUID)
RETURNS UUID
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
DECLARE
    found UUID;
BEGIN
    PERFORM set_config('app.queue_entry_locate', 'on', true);
    IF p_entry IS NOT NULL THEN
        SELECT e.tenant_id INTO found FROM queue_entries e WHERE e.id = p_entry;
    ELSIF p_offer IS NOT NULL THEN
        SELECT e.tenant_id INTO found FROM queue_entries e
         WHERE e.offer_id = p_offer AND e.status IN ('offered', 'connected')
         LIMIT 1;
    END IF;
    PERFORM set_config('app.queue_entry_locate', '', true);
    RETURN found;
END
$$;

REVOKE ALL ON FUNCTION queue_entry_tenant(UUID, UUID) FROM PUBLIC;

-- pbx-queues task 3.5: the dispatcher manager tries every enabled queue's
-- lock every 5 s on every instance (design D5), so it lists the enabled
-- queues of every tenant through one flag-gated read (D-101, the 0016
-- pattern): a SELECT-only policy on queues that applies only while
-- app.queue_dispatch is 'on', set by this function alone for its one query
-- and cleared before it returns. It returns tenant and queue ids and
-- nothing else; each dispatcher then works under its tenant's RLS. Added
-- before 0034 was first deployed, as queue_entry_tenant was.
CREATE POLICY queue_dispatch_list ON queues
    FOR SELECT USING (current_setting('app.queue_dispatch', true) = 'on');

CREATE FUNCTION queue_dispatch_candidates()
RETURNS TABLE (tenant_id UUID, queue_id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.queue_dispatch', 'on', true);
    RETURN QUERY
        SELECT q.tenant_id, q.id FROM queues q
         WHERE q.enabled
         ORDER BY q.tenant_id, q.id;
    PERFORM set_config('app.queue_dispatch', '', true);
END
$$;

REVOKE ALL ON FUNCTION queue_dispatch_candidates() FROM PUBLIC;
