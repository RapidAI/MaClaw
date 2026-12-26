-- Migration 006: Add indexed workflow_instances fields extracted from instance_data
-- Keeps Postgres deployments aligned with PgInstanceStore queries and SQLite migrations.

ALTER TABLE workflow_instances ADD COLUMN IF NOT EXISTS workflow_name TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_instances ADD COLUMN IF NOT EXISTS initiator_id TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_instances ADD COLUMN IF NOT EXISTS initiator_name TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_instances ADD COLUMN IF NOT EXISTS approver_id TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_instances ADD COLUMN IF NOT EXISTS result TEXT NOT NULL DEFAULT '';

UPDATE workflow_instances
SET workflow_name = COALESCE(instance_data::jsonb->>'workflow_name', ''),
    initiator_id = COALESCE(instance_data::jsonb->>'initiator_id', ''),
    initiator_name = COALESCE(instance_data::jsonb->>'initiator_name', ''),
    approver_id = COALESCE(instance_data::jsonb->>'approver_id', ''),
    result = COALESCE(instance_data::jsonb->>'result', '')
WHERE workflow_name = '' AND initiator_id = '' AND approver_id = '' AND result = ''
  AND instance_data IS NOT NULL AND instance_data::text <> '' AND instance_data::text <> '{}';

CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_status_approver
    ON workflow_instances(tenant_id, status, approver_id, created_at);
CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_initiator_created
    ON workflow_instances(tenant_id, initiator_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_wf_inst_tenant_initiator_completed
    ON workflow_instances(tenant_id, initiator_id, status, completed_at DESC);
