-- +goose Up
-- +goose StatementBegin
SET LOCAL ROLE migrator;
ALTER TABLE qi.plugin_configs ADD COLUMN login_config_id uuid REFERENCES qi.plugin_configs(id) ON DELETE SET NULL;
ALTER TABLE qi.plugin_configs ADD CONSTRAINT plugin_configs_login_not_self CHECK (login_config_id IS NULL OR login_config_id <> id);
RESET ROLE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL ROLE migrator;
ALTER TABLE qi.plugin_configs DROP CONSTRAINT plugin_configs_login_not_self;
ALTER TABLE qi.plugin_configs DROP COLUMN login_config_id;
RESET ROLE;
-- +goose StatementEnd
