-- 0031 and 0040 also run on fresh databases. schema.sql must not recreate
-- these columns on subsequent opens.
ALTER TABLE tasks DROP COLUMN IF EXISTS turbo;
ALTER TABLE conversations DROP COLUMN IF EXISTS turbo;

-- A company snapshot can be read independently of its scope row. Remove only
-- snapshots belonging to a retired grant, never another company's grant.
DELETE FROM task_scope_egress e
USING task_scope s
WHERE s.task_id = e.task_id AND s.company_id = e.company_id
  AND s.kind = 'company' AND s.source IN ('turbo', 'auto')
  AND NOT EXISTS (
      SELECT 1 FROM task_scope keep
      WHERE keep.task_id = e.task_id AND keep.company_id = e.company_id
        AND keep.kind = 'company' AND keep.source IN ('manual', 'agent')
        AND keep.approved_by_operator AND NOT keep.expanded
  );

-- Bulk promotion kept the 'auto' source on discovery rows. A real operator
-- re-approval instead writes 'manual'. Keep the discoveries, not their grants.
UPDATE task_scope SET approved_by_operator = false
WHERE source = 'auto' AND approved_by_operator;
DELETE FROM task_scope WHERE source = 'turbo';
ALTER TABLE task_scope DROP CONSTRAINT IF EXISTS task_scope_source_check;
ALTER TABLE task_scope ADD CONSTRAINT task_scope_source_check
    CHECK (source IN ('auto', 'agent', 'manual'));

-- A pin stores a login, not an actor class. Prefer the audit actor so a
-- human named "turbo" keeps independent grants. Fail closed on orphan markers.
-- writeTargetPin unions previous addresses into the next version. For a
-- mixed chain, keep only IPs independently approved by humans. A revocation
-- starts a new chain; no old version is ever reactivated.
WITH history AS (
    SELECT p.*, i.audit,
           (i.decided_by IS NOT DISTINCT FROM 'turbo' OR
            (p.decided_by = 'turbo' AND i.decided_by IS DISTINCT FROM 'human')) AS retired,
           max(p.version) FILTER (WHERE p.status = 'revoked') OVER (
               PARTITION BY p.task_id, p.conversation_id, p.host, p.port
           ) AS last_revoked
    FROM target_pins p LEFT JOIN intercept_pending i ON i.id = p.intercept_id
), live_chain AS (
    SELECT h.*, min(version) FILTER (WHERE retired) OVER pin AS first_retired,
           max(id) FILTER (WHERE status = 'active') OVER pin AS active_id
    FROM history h
    WHERE version > COALESCE(last_revoked, 0) AND status IN ('superseded','active')
    WINDOW pin AS (PARTITION BY task_id, conversation_id, host, port)
), manual AS (
    -- Before the first automatic decision the entire pin was manual.
    -- Afterwards only resolved_ips, not the cumulative pinned_ips, proves
    -- an independent human approval. Never add addresses to the current set.
    SELECT h.active_id, array_agg(DISTINCT ip ORDER BY ip) AS ips,
           (array_agg(h.id ORDER BY h.version DESC))[1] AS human_id
    FROM live_chain h
    JOIN target_pins current_pin ON current_pin.id = h.active_id
    CROSS JOIN LATERAL unnest(h.pinned_ips) ip
    WHERE h.first_retired IS NOT NULL AND NOT h.retired AND ip = ANY(current_pin.pinned_ips)
      AND (h.version < h.first_retired OR (h.audit #> '{targets,0,resolved_ips}') ? ip)
    GROUP BY h.active_id
), closed AS (
    UPDATE target_pins p
    SET status = CASE WHEN a.retired OR m.ips IS NULL THEN 'revoked' ELSE 'superseded' END,
        revoked_at = CASE WHEN a.retired OR m.ips IS NULL THEN now() END,
        revoked_reason = CASE WHEN a.retired OR m.ips IS NULL THEN 'turbo_removed' ELSE '' END
    FROM live_chain a LEFT JOIN manual m ON m.active_id = a.id
    WHERE p.id = a.id AND a.status = 'active' AND a.first_retired IS NOT NULL
      AND (a.retired OR m.ips IS DISTINCT FROM a.pinned_ips)
    RETURNING p.version, m.human_id, m.ips
)
-- Preserve old pin versions and their audit references. Only a separate
-- human decision can supply the provenance of the replacement version.
INSERT INTO target_pins(task_id, conversation_id, host, port, version, pinned_ips,
                        resolver, resolved_at, intercept_id, decided_by, decided_from, name_only_effective)
SELECT h.task_id, h.conversation_id, h.host, h.port, c.version + 1, c.ips,
       h.resolver, h.resolved_at, h.intercept_id, h.decided_by, h.decided_from, h.name_only_effective
FROM closed c JOIN target_pins h ON h.id = c.human_id;

-- Reject reclassification or mutation of a retired decision, including late
-- callbacks. Preserve normal archive/retention and FK cleanup semantics.
CREATE OR REPLACE FUNCTION protect_retired_decision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'retired approval decisions are read-only' USING ERRCODE = '23514';
END $$;
DROP TRIGGER IF EXISTS trg_retired_decision ON intercept_pending;
CREATE TRIGGER trg_retired_decision
BEFORE UPDATE OF id, status, decided_by, decided_at, decision_source, audit, reason,
    tool_input, tool_name, target_key, task_id, conversation_id, agent_name, created_at
ON intercept_pending FOR EACH ROW
WHEN (OLD.decided_by = 'turbo' OR NEW.decided_by = 'turbo')
EXECUTE FUNCTION protect_retired_decision();
