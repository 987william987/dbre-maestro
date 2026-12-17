ALTER TABLE sessions
    ADD INDEX idx_sessions_user (user_id),
    DROP INDEX idx_sessions_user_summary;
