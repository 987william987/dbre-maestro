-- Runs waiting for a confirmation have no meaning without retention.
DELETE FROM partition_policy_runs WHERE action = 'drop';

ALTER TABLE partition_policy_runs
    MODIFY COLUMN outcome VARCHAR(16) NOT NULL,
    DROP KEY idx_partition_policy_runs_action,
    DROP COLUMN action;

ALTER TABLE partition_policies
    DROP COLUMN retention_auto,
    DROP COLUMN retention_unit,
    DROP COLUMN retention_value,
    DROP COLUMN retention_mode;
