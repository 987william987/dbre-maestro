ALTER TABLE db_object_snapshots
    ADD COLUMN instant_row_versions INT UNSIGNED NULL AFTER index_size_bytes;

CREATE TABLE IF NOT EXISTS db_partition_snapshots (
    id                        BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    snapshot_at               DATETIME(6)     NOT NULL,
    db_connection_id          BIGINT UNSIGNED NOT NULL,
    connection_name_snapshot  VARCHAR(128)    NOT NULL,
    cluster_name              VARCHAR(255)    NULL,
    node_name                 VARCHAR(255)    NULL,
    database_name             VARCHAR(255)    NOT NULL,
    table_name                VARCHAR(255)    NOT NULL,
    partition_method          VARCHAR(32)     NOT NULL,
    subpartition_method       VARCHAR(32)     NULL,
    partition_expression      TEXT            NOT NULL,
    partition_count           INT UNSIGNED    NOT NULL,
    key_column_type           VARCHAR(64)     NULL,
    key_column_auto_increment TINYINT(1)      NOT NULL DEFAULT 0,
    auto_increment_value      BIGINT UNSIGNED NULL,
    partitions_json           JSON            NOT NULL,
    created_at                DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (id),
    KEY idx_partition_snapshot_conn (db_connection_id),
    KEY idx_partition_snapshot_table (database_name, table_name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
