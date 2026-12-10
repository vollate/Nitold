-- +goose NO TRANSACTION
-- +goose Up
SET ROLE migrator;
ALTER TYPE qi.archive_status ADD VALUE IF NOT EXISTS 'missing';
RESET ROLE;

-- +goose Down
SELECT 1;
