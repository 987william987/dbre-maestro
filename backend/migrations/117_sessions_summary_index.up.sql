-- The users list shows each user's last login and number of active sessions. That is one aggregate over all of
-- the users' session rows, and with only (user_id) indexed MySQL had to read every row from the table to get
-- created_at / expires_at / revoked_at. This index holds all four columns, so the aggregate reads the index alone.
-- It also starts with user_id, so it replaces idx_sessions_user.
ALTER TABLE sessions
    ADD INDEX idx_sessions_user_summary (user_id, created_at, expires_at, revoked_at),
    DROP INDEX idx_sessions_user;
