-- +goose Up
-- At most one goal is active: the one Today shows and whose required monthly
-- contribution enters the cash projection on contribution_day (clamped to the
-- month's last day, so 31 is always the last one). Existing goals stay inactive.
ALTER TABLE goals ADD COLUMN is_active INTEGER NOT NULL DEFAULT 0 CHECK (is_active IN (0, 1));
ALTER TABLE goals ADD COLUMN contribution_day INTEGER NOT NULL DEFAULT 31 CHECK (contribution_day BETWEEN 1 AND 31);
CREATE UNIQUE INDEX uq_goals_one_active ON goals (is_active) WHERE is_active = 1;

-- +goose Down
DROP INDEX uq_goals_one_active;
ALTER TABLE goals DROP COLUMN contribution_day;
ALTER TABLE goals DROP COLUMN is_active;
