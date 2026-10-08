CREATE TABLE change_plans (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    plan_no VARCHAR(32) NOT NULL,
    title VARCHAR(255) NOT NULL,
    description TEXT NULL,
    submitter_id BIGINT UNSIGNED NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'draft',
    current_stage_position INT UNSIGNED NULL,
    preview_hash CHAR(64) NULL,
    stable_error_code VARCHAR(64) NULL,
    error_summary VARCHAR(512) NULL,
    submitted_at DATETIME(6) NULL,
    completed_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_change_plans_no (plan_no),
    KEY idx_change_plans_owner_created (submitter_id, created_at, id),
    CONSTRAINT chk_change_plans_status CHECK (status IN ('draft','active','blocked','completed','cancelled')),
    CONSTRAINT fk_change_plans_submitter FOREIGN KEY (submitter_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE change_plan_stages (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    change_plan_id BIGINT UNSIGNED NOT NULL,
    position INT UNSIGNED NOT NULL,
    name VARCHAR(255) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'waiting',
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_change_plan_stage_position (change_plan_id, position),
    CONSTRAINT chk_change_plan_stages_status CHECK (status IN ('waiting','active','blocked','completed','cancelled')),
    CONSTRAINT fk_change_plan_stages_plan FOREIGN KEY (change_plan_id) REFERENCES change_plans(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE change_plan_items (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    change_plan_stage_id BIGINT UNSIGNED NOT NULL,
    position INT UNSIGNED NOT NULL,
    ticket_type VARCHAR(16) NOT NULL,
    db_connection_id BIGINT UNSIGNED NOT NULL,
    database_name VARCHAR(255) NOT NULL,
    title VARCHAR(255) NOT NULL,
    description TEXT NULL,
    sql_content MEDIUMTEXT NOT NULL,
    sql_sha256 CHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'draft',
    ticket_id BIGINT UNSIGNED NULL,
    materialization_key CHAR(36) NOT NULL,
    stable_error_code VARCHAR(64) NULL,
    error_summary VARCHAR(512) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_change_plan_item_position (change_plan_stage_id, position),
    UNIQUE KEY uk_change_plan_item_ticket (ticket_id),
    UNIQUE KEY uk_change_plan_item_materialization (materialization_key),
    KEY idx_change_plan_items_connection (db_connection_id),
    CONSTRAINT chk_change_plan_items_type CHECK (ticket_type IN ('ddl','dml')),
    CONSTRAINT chk_change_plan_items_status CHECK (status IN ('draft','waiting_dependency','reviewing','review_failed','materializing','ticket_created','blocked','cancelled')),
    CONSTRAINT fk_change_plan_items_stage FOREIGN KEY (change_plan_stage_id) REFERENCES change_plan_stages(id) ON DELETE CASCADE,
    CONSTRAINT fk_change_plan_items_connection FOREIGN KEY (db_connection_id) REFERENCES db_connections(id),
    CONSTRAINT fk_change_plan_items_ticket FOREIGN KEY (ticket_id) REFERENCES tickets(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

ALTER TABLE tickets
    ADD COLUMN source_change_plan_item_id BIGINT UNSIGNED NULL,
    ADD UNIQUE KEY uk_tickets_source_change_plan_item (source_change_plan_item_id),
    ADD CONSTRAINT fk_tickets_source_change_plan_item FOREIGN KEY (source_change_plan_item_id) REFERENCES change_plan_items(id);
