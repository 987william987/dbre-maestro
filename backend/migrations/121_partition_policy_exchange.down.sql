-- Without the exchange mode these policies must not fall back to dropping data.
UPDATE partition_policies SET retention_mode = 'none', retention_auto = 0 WHERE retention_mode = 'exchange';

ALTER TABLE partition_policies
    DROP COLUMN archive_database;
