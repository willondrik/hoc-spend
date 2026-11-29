-- Records the House profile page's explicit historical-information banner.
-- FALSE means no former-member banner has been observed; it does not prove that
-- an identity without a parsed House profile is currently serving.

BEGIN;

ALTER TABLE mps
    ADD COLUMN IF NOT EXISTS is_former_member BOOLEAN NOT NULL DEFAULT FALSE;

COMMIT;