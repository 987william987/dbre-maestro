package model

import "time"

type MFAChallenge struct {
	ID      uint64 `db:"id"`
	TokenID string `db:"token_id"`
	UserID  uint64 `db:"user_id"`
	Setup   bool   `db:"setup"`
	// AuthMethod and AuthProvider are how the sign-in that needs this code started (password, lark, sso and
	// its provider). The session created once the code is accepted records them.
	AuthMethod   string     `db:"auth_method"`
	AuthProvider string     `db:"auth_provider"`
	ExpiresAt    time.Time  `db:"expires_at"`
	AttemptCount int        `db:"attempt_count"`
	UsedAt       *time.Time `db:"used_at"`
	RevokedAt    *time.Time `db:"revoked_at"`
	CreatedIP    *string    `db:"created_ip"`
	CreatedAt    time.Time  `db:"created_at"`
}
