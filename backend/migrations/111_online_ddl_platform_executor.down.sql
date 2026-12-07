-- Fails while runs started by the platform (executor_id = 0) exist; delete or reassign them first.
ALTER TABLE ticket_online_ddl_runs
    MODIFY COLUMN executor_id BIGINT UNSIGNED NOT NULL,
    ADD CONSTRAINT fk_online_ddl_executor FOREIGN KEY (executor_id) REFERENCES users(id);
