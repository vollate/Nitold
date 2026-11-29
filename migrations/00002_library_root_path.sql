-- +goose Up
-- The table-level qi_app DML grants from 00001 cover new columns as well.
ALTER TABLE qi.libraries
  ADD COLUMN root_path text NOT NULL DEFAULT ''
  CHECK (length(root_path) <= 1024 AND position('..' IN root_path) = 0 AND left(root_path, 1) <> '/');

-- +goose Down
ALTER TABLE qi.libraries DROP COLUMN root_path;
