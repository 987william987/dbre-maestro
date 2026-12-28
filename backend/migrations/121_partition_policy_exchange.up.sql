-- Partition policies, third part: a partition past the retention can be exchanged out into a table of its
-- own (retention_mode 'exchange') instead of dropped. archive_database is where that table goes; empty means
-- the database of the partitioned table.
ALTER TABLE partition_policies
    ADD COLUMN archive_database VARCHAR(64) NOT NULL DEFAULT '' AFTER retention_auto;
