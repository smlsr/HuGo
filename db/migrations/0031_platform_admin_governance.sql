-- 0031_platform_admin_governance.sql  CR-034; expand-only, idempotent.
-- Adds:
--   1. Org-level inference governance columns on team_inference_policies:
--      - cloud_inference_enabled (enable/disable HuGo Cloud Inference / Bifrost per Org)
--      - allow_personal_byok (allow or disable Personal BYOK tokens per Org)
--   2. Dedicated cloud_inference_models jsonb column on plans (kept synchronized
--      with plans.entitlements->>'cloud_inference_models' for backwards compatibility).
-- +goose Up
ALTER TABLE team_inference_policies
  ADD COLUMN IF NOT EXISTS cloud_inference_enabled boolean NOT NULL DEFAULT true;

ALTER TABLE team_inference_policies
  ADD COLUMN IF NOT EXISTS allow_personal_byok boolean NOT NULL DEFAULT true;

ALTER TABLE plans
  ADD COLUMN IF NOT EXISTS cloud_inference_models jsonb NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE plans
  DROP COLUMN IF EXISTS cloud_inference_models;

ALTER TABLE team_inference_policies
  DROP COLUMN IF EXISTS allow_personal_byok;

ALTER TABLE team_inference_policies
  DROP COLUMN IF EXISTS cloud_inference_enabled;
