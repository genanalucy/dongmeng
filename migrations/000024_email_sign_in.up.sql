BEGIN;

-- Set once the account holder proved control of users.email: by typing a code
-- sent to it, or because Apple verified it. An address typed at registration
-- or in the profile proves nothing, so a mailbox owner must not be let into
-- such an account on the strength of a code alone.
ALTER TABLE users ADD COLUMN email_verified_at timestamptz;

UPDATE users u SET email_verified_at = a.created_at
FROM apple_identities a
WHERE a.user_id = u.id AND a.email = u.email;

-- Deleting an account used to leave its Apple link behind, and the next Sign
-- in with Apple was then refused as disabled forever.
DELETE FROM apple_identities a USING users u
WHERE u.id = a.user_id AND u.deleted_at IS NOT NULL;

-- At most one live code per address. Request limits reuse
-- email_verification_rate_limits, whose key hashes are separated by purpose.
CREATE TABLE email_sign_in_codes (
    email text PRIMARY KEY,
    code_hash bytea NOT NULL,
    code_salt bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    attempt_count integer NOT NULL DEFAULT 0,
    sent_at timestamptz NOT NULL,
    CONSTRAINT email_sign_in_codes_email_normalized CHECK (email = lower(btrim(email)) AND length(email) BETWEEN 3 AND 254),
    CONSTRAINT email_sign_in_codes_hash_valid CHECK (octet_length(code_hash) = 32 AND octet_length(code_salt) BETWEEN 16 AND 64),
    CONSTRAINT email_sign_in_codes_attempts_valid CHECK (attempt_count BETWEEN 0 AND 5),
    CONSTRAINT email_sign_in_codes_period_valid CHECK (expires_at > sent_at)
);

CREATE INDEX email_sign_in_codes_expires_at_idx ON email_sign_in_codes (expires_at);

COMMIT;
