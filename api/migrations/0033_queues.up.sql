-- pbx-queues task 2.2 (design D3; LLD-03 §3.3 data model): queues and
-- their members. Only the R1.0 columns are created: callback_*,
-- moh_class_id, monitoring_allowed and recording_policy come with the
-- changes that give them behaviour (design D3 departure). queue_supervisors
-- is pbx-supervision's.
--
-- The three destinations are D-91 flow destinations stored as
-- {"kind": ..., "ref": ...}; a queue ref is the JSON string
-- {"queue_id": "<uuid>", "priority": 0-9}. version backs the etag.
CREATE TABLE IF NOT EXISTS queues (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    number VARCHAR(16),
    name VARCHAR(100) NOT NULL,
    strategy VARCHAR(16) NOT NULL DEFAULT 'longest_idle',
    rr_last_position SMALLINT NOT NULL DEFAULT 0,
    weight SMALLINT NOT NULL DEFAULT 0,
    ring_seconds INT NOT NULL DEFAULT 15,
    retry_seconds INT NOT NULL DEFAULT 5,
    ring_in_use BOOLEAN NOT NULL DEFAULT FALSE,
    autopause_after_missed SMALLINT NOT NULL DEFAULT 2,
    wrapup_seconds INT NOT NULL DEFAULT 15,
    max_wait_seconds INT NOT NULL DEFAULT 600,
    max_waiting INT NOT NULL DEFAULT 50,
    join_when VARCHAR(8) NOT NULL DEFAULT 'staffed',
    leave_when VARCHAR(9) NOT NULL DEFAULT 'unstaffed',
    leave_grace_seconds INT NOT NULL DEFAULT 30,
    overflow_destination JSONB NOT NULL,
    no_agents_destination JSONB,
    full_destination JSONB,
    join_prompt TEXT,
    announce_mode VARCHAR(8) NOT NULL DEFAULT 'both',
    announce_first_seconds INT NOT NULL DEFAULT 15,
    announce_every_seconds INT NOT NULL DEFAULT 60,
    periodic_prompt TEXT,
    periodic_every_seconds INT NOT NULL DEFAULT 0,
    agent_announce_prompt TEXT,
    sl_threshold_seconds INT NOT NULL DEFAULT 20,
    short_abandon_seconds INT NOT NULL DEFAULT 5,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT queues_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT queues_tenant_name_key UNIQUE (tenant_id, name),
    CONSTRAINT queues_tenant_number_key UNIQUE (tenant_id, number),
    CONSTRAINT queues_strategy_check
        CHECK (strategy IN ('ring_all', 'longest_idle', 'round_robin', 'fewest_calls', 'linear', 'random')),
    CONSTRAINT queues_name_check CHECK (name <> ''),
    CONSTRAINT queues_number_check CHECK (number ~ '^[0-9]{1,16}$'),
    CONSTRAINT queues_weight_check CHECK (weight BETWEEN 0 AND 9),
    CONSTRAINT queues_ring_seconds_check CHECK (ring_seconds BETWEEN 5 AND 120),
    CONSTRAINT queues_retry_seconds_check CHECK (retry_seconds BETWEEN 0 AND 60),
    CONSTRAINT queues_autopause_check CHECK (autopause_after_missed BETWEEN 0 AND 10),
    CONSTRAINT queues_wrapup_check CHECK (wrapup_seconds BETWEEN 0 AND 600),
    CONSTRAINT queues_max_wait_check CHECK (max_wait_seconds BETWEEN 30 AND 7200),
    CONSTRAINT queues_max_waiting_check CHECK (max_waiting BETWEEN 1 AND 500),
    CONSTRAINT queues_join_when_check CHECK (join_when IN ('always', 'staffed', 'ready')),
    CONSTRAINT queues_leave_when_check CHECK (leave_when IN ('never', 'unstaffed')),
    CONSTRAINT queues_leave_grace_check CHECK (leave_grace_seconds BETWEEN 0 AND 300),
    CONSTRAINT queues_announce_mode_check CHECK (announce_mode IN ('none', 'position', 'ewt', 'both')),
    CONSTRAINT queues_announce_first_check CHECK (announce_first_seconds BETWEEN 0 AND 120),
    CONSTRAINT queues_announce_every_check
        CHECK (announce_every_seconds = 0 OR announce_every_seconds BETWEEN 30 AND 600),
    CONSTRAINT queues_periodic_every_check
        CHECK (periodic_every_seconds = 0 OR periodic_every_seconds BETWEEN 30 AND 600),
    CONSTRAINT queues_sl_threshold_check CHECK (sl_threshold_seconds BETWEEN 5 AND 600),
    CONSTRAINT queues_short_abandon_check CHECK (short_abandon_seconds BETWEEN 0 AND 30),
    CONSTRAINT queues_version_check CHECK (version >= 1)
);
ALTER TABLE queues ENABLE ROW LEVEL SECURITY;
ALTER TABLE queues FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_queues ON queues
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON queues TO atsapbx_app;

-- One row per membership. A member is an agent profile (created by
-- AddQueueMember); both keys are composite so neither the queue nor the
-- agent can be another tenant's (INV-10). Removing a queue removes its
-- memberships; the agent profile stays.
CREATE TABLE IF NOT EXISTS queue_members (
    tenant_id UUID NOT NULL,
    queue_id UUID NOT NULL,
    principal_id UUID NOT NULL,
    penalty SMALLINT NOT NULL DEFAULT 0,
    position SMALLINT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    PRIMARY KEY (tenant_id, queue_id, principal_id),
    CONSTRAINT queue_members_position_key UNIQUE (tenant_id, queue_id, position),
    CONSTRAINT queue_members_queue_fkey FOREIGN KEY (tenant_id, queue_id)
        REFERENCES queues (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT queue_members_agent_fkey FOREIGN KEY (tenant_id, principal_id)
        REFERENCES agents (tenant_id, principal_id) ON DELETE CASCADE,
    CONSTRAINT queue_members_penalty_check CHECK (penalty BETWEEN 0 AND 9),
    CONSTRAINT queue_members_position_check CHECK (position BETWEEN 1 AND 500)
);
-- An agent's memberships (login refusal, acd_wake payload).
CREATE INDEX IF NOT EXISTS queue_members_principal ON queue_members (tenant_id, principal_id);
ALTER TABLE queue_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE queue_members FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_queue_members ON queue_members
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON queue_members TO atsapbx_app;
