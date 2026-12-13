-- 0029_user_password_credentials.sql  CR-022; expand-only, idempotent.
-- First-party username/email + Argon2id password credentials table.
-- +goose Up
CREATE TABLE IF NOT EXISTS user_password_credentials (
  user_id char(26) PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  username varchar(64),
  password_hash text NOT NULL,
  must_change_password boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_user_password_credentials_username
  ON user_password_credentials ((LOWER(username)))
  WHERE username IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS uq_user_password_credentials_username;
DROP TABLE IF EXISTS user_password_credentials;
