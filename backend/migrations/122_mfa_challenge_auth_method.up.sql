-- The sign-in a TOTP challenge belongs to. The session created after the code is accepted records it;
-- without it every sign-in that needed a code was recorded as a password sign-in.
ALTER TABLE mfa_challenges
    ADD COLUMN auth_method VARCHAR(32) NOT NULL DEFAULT 'password' AFTER setup,
    ADD COLUMN auth_provider VARCHAR(64) NOT NULL DEFAULT '' AFTER auth_method;
