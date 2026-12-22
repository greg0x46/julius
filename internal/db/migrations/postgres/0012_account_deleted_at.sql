-- +goose Up
-- Deleting an account is a soft delete, like financial_transactions.deleted_at:
-- raw imports and decision events are append-only and reference its rows.
ALTER TABLE financial_accounts ADD COLUMN deleted_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE financial_accounts DROP COLUMN deleted_at;
