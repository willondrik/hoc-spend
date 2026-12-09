-- House Officer summaries historically stored honorifics in people.first_name
-- (for example, "Hon. Andrew" and "Right Hon. Mark"). MP parsing removes the
-- same display-only prefixes, so normalize Officer-linked people to canonical
-- names as well. Existing foreign keys remain attached to the same person IDs.

BEGIN;

WITH officer_people AS (
    SELECT DISTINCT person_id
    FROM report_subjects
    WHERE subject_kind = 'officer'
      AND person_id IS NOT NULL
), normalized AS (
    SELECT
        people.id,
        regexp_replace(
            people.first_name,
            '^(The Right Hon[.]|Right Hon[.]|The Hon[.]|Hon[.]|The Honourable|Honourable|The Honorable|Honorable)[[:space:]]+',
            '',
            'i'
        ) AS first_name
    FROM people
    JOIN officer_people ON officer_people.person_id = people.id
    WHERE people.first_name ~* '^(the right hon[.]|right hon[.]|the hon[.]|hon[.]|the honourable|honourable|the honorable|honorable)[[:space:]]+'
)
UPDATE people
SET
    first_name = btrim(normalized.first_name),
    updated_at = CURRENT_TIMESTAMP
FROM normalized
WHERE people.id = normalized.id
  AND people.first_name IS DISTINCT FROM btrim(normalized.first_name);

COMMIT;