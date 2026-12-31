-- An agent account answers on behalf of the people who ask it, so the platform has to know which accounts
-- are agents and whether an asker without access is only reported (observe) or refused (enforce).
ALTER TABLE users
    ADD COLUMN account_type VARCHAR(16) NOT NULL DEFAULT 'user' AFTER is_active,
    ADD COLUMN agent_requester_mode VARCHAR(16) NOT NULL DEFAULT 'observe' AFTER account_type;
