-- Partition policies, second part: what happens to partitions older than the retention.
ALTER TABLE partition_policies
    -- 'none' keeps every partition; 'drop' drops the ones past the retention.
    ADD COLUMN retention_mode  VARCHAR(16)  NOT NULL DEFAULT 'none' AFTER create_count,
    -- How much is kept: that many days of data (retention_unit 'days', time-based tables only) or that many
    -- partitions counting back from the one being written to ('partitions').
    ADD COLUMN retention_value INT UNSIGNED NOT NULL DEFAULT 0 AFTER retention_mode,
    ADD COLUMN retention_unit  VARCHAR(16)  NOT NULL DEFAULT 'days' AFTER retention_value,
    -- 0: the platform only lists the expired partitions and a DBA confirms the drop. 1: it drops them itself.
    ADD COLUMN retention_auto  TINYINT(1)   NOT NULL DEFAULT 0 AFTER retention_unit;

-- A daily check now has two parts, each with its own record: creating partitions and dropping old ones.
ALTER TABLE partition_policy_runs
    ADD COLUMN action VARCHAR(16) NOT NULL DEFAULT 'create' AFTER policy_id,
    -- 'awaiting_confirmation' does not fit the original 16 characters.
    MODIFY COLUMN outcome VARCHAR(32) NOT NULL,
    ADD KEY idx_partition_policy_runs_action (policy_id, action, id);
