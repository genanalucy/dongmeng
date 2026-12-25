BEGIN;

-- Sign in with Apple links one Apple user identifier (the identity token's
-- team-scoped `sub`) to exactly one account. Apple-only accounts get a
-- reserved placeholder email when Apple shares none, and an unusable random
-- password hash, so the existing users constraints stay unchanged.
CREATE TABLE apple_identities (
    subject text PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email text,
    created_at timestamptz NOT NULL,
    last_login_at timestamptz NOT NULL,
    CONSTRAINT apple_identities_subject_valid CHECK (length(subject) BETWEEN 1 AND 255 AND subject = btrim(subject)),
    CONSTRAINT apple_identities_email_normalized CHECK (email IS NULL OR (email = lower(btrim(email)) AND length(email) BETWEEN 3 AND 254)),
    CONSTRAINT apple_identities_login_valid CHECK (last_login_at >= created_at),
    CONSTRAINT apple_identities_user_unique UNIQUE (user_id)
);

COMMIT;
