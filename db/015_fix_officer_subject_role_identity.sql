-- House Officer quarterly summaries are assignments, not one row per person.
-- A person can hold multiple disclosed roles within the same reporting period.
--
-- Earlier schemas keyed officer subjects only by (report_id, person_id), which
-- caused later roles to overwrite earlier roles and their summary totals. Make
-- role non-null so it can safely participate in the partial officer-only key.

BEGIN;

ALTER TABLE report_subjects
    ALTER COLUMN role SET DEFAULT '';

UPDATE report_subjects
SET role = ''
WHERE role IS NULL;

ALTER TABLE report_subjects
    ALTER COLUMN role SET NOT NULL;

ALTER TABLE report_subjects
    DROP CONSTRAINT IF EXISTS report_subjects_report_person_key;

CREATE UNIQUE INDEX IF NOT EXISTS report_subjects_officer_report_person_role_key
    ON report_subjects (report_id, person_id, role)
    WHERE subject_kind = 'officer';

COMMIT;