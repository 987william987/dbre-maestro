DROP TABLE IF EXISTS db_partition_snapshots;

ALTER TABLE db_object_snapshots
    DROP COLUMN instant_row_versions;
