-- 0031_platform_admin_governance.sql  CR-034; expand-only, idempotent.
-- Adds:
--   1. Org-level inference governance columns on team_inference_policies:
--      - cloud_inference_enabled (enable/disable HuGo Cloud Inference / Bifrost per Org)
--      - allow_personal_byok (allow or disable Personal BYOK tokens per Org)
--      - enabled_models_restricted (false when a row holds only platform org governance
--        defaults before an Org Admin saves an explicit enabled_models allowlist;
--        defaults to true for all existing rows and Org Admin policy saves)
--   2. Dedicated nullable cloud_inference_models jsonb column on plans, backfilled
--      and kept synchronized with plans.entitlements->'cloud_inference_models' via trigger
--      (NULL means unconstrained legacy plan; JSON array means explicit allowlist).
-- +goose Up
ALTER TABLE team_inference_policies
  ADD COLUMN IF NOT EXISTS cloud_inference_enabled boolean NOT NULL DEFAULT true;

ALTER TABLE team_inference_policies
  ADD COLUMN IF NOT EXISTS allow_personal_byok boolean NOT NULL DEFAULT true;

ALTER TABLE team_inference_policies
  ADD COLUMN IF NOT EXISTS enabled_models_restricted boolean NOT NULL DEFAULT true;

ALTER TABLE plans
  ADD COLUMN IF NOT EXISTS cloud_inference_models jsonb DEFAULT NULL;

UPDATE plans
  SET cloud_inference_models = entitlements->'cloud_inference_models'
  WHERE entitlements ? 'cloud_inference_models'
    AND cloud_inference_models IS NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION hugo_plans_sync_cloud_inference_models()
RETURNS trigger AS $$
BEGIN
  IF NEW.entitlements IS NOT NULL AND (NEW.entitlements ? 'cloud_inference_models') THEN
    NEW.cloud_inference_models := NEW.entitlements->'cloud_inference_models';
  ELSE
    NEW.cloud_inference_models := NULL;
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS trg_plans_sync_cloud_inference_models ON plans;
CREATE TRIGGER trg_plans_sync_cloud_inference_models
  BEFORE INSERT OR UPDATE OF entitlements ON plans
  FOR EACH ROW EXECUTE FUNCTION hugo_plans_sync_cloud_inference_models();

-- +goose Down
DROP TRIGGER IF EXISTS trg_plans_sync_cloud_inference_models ON plans;
DROP FUNCTION IF EXISTS hugo_plans_sync_cloud_inference_models();

ALTER TABLE plans
  DROP COLUMN IF EXISTS cloud_inference_models;

ALTER TABLE team_inference_policies
  DROP COLUMN IF EXISTS enabled_models_restricted;

ALTER TABLE team_inference_policies
  DROP COLUMN IF EXISTS allow_personal_byok;

ALTER TABLE team_inference_policies
  DROP COLUMN IF EXISTS cloud_inference_enabled;
