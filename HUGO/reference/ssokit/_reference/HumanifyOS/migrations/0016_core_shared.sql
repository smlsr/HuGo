-- 0016_core_shared.sql — HUMANIFYOS-CORE: audit log, engine registry, and the one additive change to RUBRIC (rubric.kind)
-- that LiteCardEngine needs (freeze #8). HTTP idempotency uses the base request_idempotency table (LOOM 0001, pkg/lib/httpx
-- P-07) — CORE has no idempotency table of its own (D-6).
-- Proven by /HOSPACK/HOS/CORE/tools/db_check.sh: AUD-append, ENG-scope, RUBRIC-kind, MIGRATIONS-set. Ends with its schema_migrations row.

-- Control-plane audit: every CRUD write in core-api. Not a txn child (control plane); enterprise-scoped.
CREATE TABLE IF NOT EXISTS core_change_log (
  log_id         TEXT PRIMARY KEY,
  enterprise_id  TEXT NOT NULL,
  tenant_id      TEXT,                                        -- when the entity belongs to a client
  entity_type    TEXT NOT NULL,                               -- 'core_client' | 'core_user' | 'core_model_purpose' | 'core_cares_profile_version' | …
  entity_id      TEXT NOT NULL,
  action         TEXT NOT NULL,                               -- created | updated | deactivated | published | assigned | login | role_granted | …
  before         JSONB,
  after          JSONB,
  reason         TEXT,
  actor          TEXT NOT NULL,                               -- user_id | 'svc:<name>'
  req_id         TEXT,
  at             TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS core_change_log_entity ON core_change_log (entity_type, entity_id, at DESC);
CREATE INDEX IF NOT EXISTS core_change_log_tenant ON core_change_log (tenant_id, at DESC);

-- Engine registry: which engines exist, their Dapr app-id, entry point, current definition/template versions, enablement per scope.
CREATE TABLE IF NOT EXISTS core_engine (
  engine         TEXT PRIMARY KEY CHECK (engine IN ('litecard','rubric','fact','score','cares')),
  app_id         TEXT NOT NULL,                               -- Dapr app-id ('rubric-engine')
  run_path       TEXT NOT NULL,                               -- '/v1/rubric-engine/run'
  topic          TEXT NOT NULL DEFAULT 'core.engine.run.requested.v1',
  template_version TEXT NOT NULL DEFAULT 'v1',
  status         TEXT NOT NULL DEFAULT 'enabled' CHECK (status IN ('enabled','disabled')),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO core_engine (engine, app_id, run_path) VALUES
  ('litecard','litecard-engine','/v1/litecard-engine/run'),
  ('rubric','rubric-engine','/v1/rubric-engine/run'),
  ('fact','fact-engine','/v1/fact-engine/run'),
  ('score','score-engine','/v1/score-engine/run'),
  ('cares','cares-engine','/v1/cares-engine/run')
ON CONFLICT (engine) DO NOTHING;

-- Per-scope enablement (a Client may switch CARES off, a Program or a LOB may switch LiteCard on instead of the full rubric).
-- T-1 shape: scope_type tenant = (tid,'*','*'), program = (tid,pid,'*'), lob = (tid,pid,sid); the enterprise default row lives
-- under the '_global' tenant. Merge order for the engines plan: '_global' → tenant → program → lob (most specific wins).
CREATE TABLE IF NOT EXISTS core_engine_scope (
  engine         TEXT NOT NULL REFERENCES core_engine(engine),
  scope_type     TEXT NOT NULL CHECK (scope_type IN ('tenant','program','lob')),
  tenant_id      TEXT NOT NULL,
  program_id     TEXT NOT NULL DEFAULT '*',
  subtenant_id   TEXT NOT NULL DEFAULT '*',
  enabled        BOOLEAN NOT NULL,
  channels       TEXT[],                                      -- null = all
  config         JSONB NOT NULL DEFAULT '{}',                 -- engine-specific knobs (e.g. cares.fallback_to_default, fact.max_facts)
  updated_by     TEXT,
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (engine, tenant_id, program_id, subtenant_id),
  FOREIGN KEY (tenant_id, program_id, subtenant_id) REFERENCES subtenants(tenant_id, program_id, subtenant_id),
  CHECK ((scope_type = 'tenant' AND program_id = '*' AND subtenant_id = '*')
      OR (scope_type = 'program' AND program_id <> '*' AND subtenant_id = '*')
      OR (scope_type = 'lob' AND program_id <> '*' AND subtenant_id <> '*'))
);

-- T-1 policy pair on core_engine_scope's own scope columns (0012 header).
ALTER TABLE core_engine_scope ENABLE ROW LEVEL SECURITY;
ALTER TABLE core_engine_scope FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS core_engine_scope_iso ON core_engine_scope;
CREATE POLICY core_engine_scope_iso ON core_engine_scope
  -- read: my tenant; my program or program-wide; my LOB or LOB-wide
  USING (tenant_id = current_setting('app.tenant_id', true)
     AND (coalesce(current_setting('app.program_id', true), '') = '' OR program_id = current_setting('app.program_id', true) OR program_id = '*')
     AND (coalesce(current_setting('app.subtenant_id', true), '') = '' OR subtenant_id = current_setting('app.subtenant_id', true) OR subtenant_id = '*'))
  -- write: a level may write only its own scope; writing '*' at a level requires that level's setting to be empty (i.e. a session above it)
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true)
     AND (coalesce(current_setting('app.program_id', true), '') = '' OR program_id = current_setting('app.program_id', true))
     AND (coalesce(current_setting('app.subtenant_id', true), '') = '' OR subtenant_id = current_setting('app.subtenant_id', true)));

-- Audit txn anchor for core.engine.scope.changed.v1 (EVENTS.md §rules): txn.kind = 'core_engine_scope', (tid, pid, sid) = the row's scope columns.
ALTER TABLE core_engine_scope ADD COLUMN IF NOT EXISTS audit_txn_id TEXT REFERENCES txn(txn_id);

-- Additive RUBRIC change: a rubric is either a full rubric or a LiteCard (all elements two-option, no rationale requested).
-- Install order is LOOM → CORE → APP → RUBRIC (D-1), so the rubric table may not exist yet when 0016 applies: the block is a
-- no-op then, and RUBRIC 0023 carries the same column (RUBRIC follow-up recorded in INTEGRATIONS.md); on a database where
-- RUBRIC was installed first this block adds it. scripts/doctor.sh asserts the column once both modules are installed.
DO $$ BEGIN
  IF to_regclass('public.rubric') IS NOT NULL THEN
    ALTER TABLE rubric ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'rubric' CHECK (kind IN ('rubric','litecard'));
  END IF;
END $$;

-- txn.kind values added by CORE: 'cares_profile', 'cares_assignment' (no schema change; documented for the kind list).
-- >>> scope write guard (C-01)

-- A LOB session reads the tenant-wide and program-wide engine scope rows through USING; without this guard it could delete
-- them and so re-enable an engine its tenant admin switched off (0001's scope_write_guard(), as on core_lob).
DROP TRIGGER IF EXISTS core_engine_scope_scope_write_guard ON core_engine_scope;
CREATE TRIGGER core_engine_scope_scope_write_guard BEFORE UPDATE OR DELETE ON core_engine_scope
  FOR EACH ROW EXECUTE FUNCTION scope_write_guard();
-- <<< scope write guard (C-01)

INSERT INTO schema_migrations (version, filename) VALUES (16, '0016_core_shared.sql')
  ON CONFLICT (version) DO NOTHING;
