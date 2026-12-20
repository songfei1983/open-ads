-- Apply the checked-in schemas when a fresh local MariaDB volume is created.
USE ssp_db;
SOURCE /migrations/ssp/000001_init_ssp_schema.up.sql;
SOURCE /migrations/ssp/000002_ssp_control_plane.up.sql;
SOURCE /migrations/ssp/000003_ssp_ledger.up.sql;
SOURCE /migrations/ssp/000004_ssp_ledger_audit.up.sql;
SOURCE /migrations/ssp/000005_ssp_click.up.sql;
SOURCE /migrations/ssp/000006_ssp_outbox_observation.up.sql;
USE dsp_db;
SOURCE /migrations/dsp/000001_init_dsp_schema.up.sql;
SOURCE /migrations/dsp/000002_add_dsp_creative_asset_registry.up.sql;
SOURCE /migrations/dsp/000003_add_dsp_published_config.up.sql;
SOURCE /migrations/dsp/000004_dsp_quarantine_resolution.up.sql;
SOURCE /migrations/dsp/000005_dsp_spend_ledger_constraints.up.sql;
SOURCE /migrations/dsp/000006_dsp_spend_audit.up.sql;
SOURCE /migrations/dsp/000007_runtime_budget_leases.up.sql;
SOURCE /migrations/dsp/000008_dsp_conversion.up.sql;
SOURCE /migrations/dsp/000009_runtime_settlement.up.sql;
