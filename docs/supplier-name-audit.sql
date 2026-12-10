-- Supplier-name normalization audit
--
-- This is a review report, not an automatic merge operation. The first query
-- identifies labels that differ only by case, punctuation, whitespace, or a
-- limited set of French diacritics. The optional second query needs pg_trgm and
-- produces spelling candidates that must be manually reviewed before aliases
-- are added to reviewedSupplierNameCases and a backfill migration.

WITH supplier_rows AS (
    SELECT 'mp_contract_expenses'::TEXT AS source, supplier FROM mp_contract_expenses
    UNION ALL SELECT 'mp_hospitality_expense_items', supplier FROM mp_hospitality_expense_items
    UNION ALL SELECT 'officer_contract_expenses', supplier FROM officer_contract_expenses
    UNION ALL SELECT 'administration_contract_suppliers', supplier FROM administration_contract_suppliers
    UNION ALL SELECT 'administration_hospitality_suppliers', supplier FROM administration_hospitality_suppliers
), names AS (
    SELECT
        supplier,
        count(*) AS occurrences,
        string_agg(DISTINCT source, ', ' ORDER BY source) AS sources,
        lower(regexp_replace(translate(
            supplier,
            'ÀÁÂÃÄÅàáâãäåÈÉÊËèéêëÌÍÎÏìíîïÒÓÔÕÖòóôõöÙÚÛÜùúûüÇçŒœ',
            'AAAAAAaaaaaaEEEEeeeeIIIIiiiiOOOOOoooooUUUUuuuuCCOEoe'
        ), '[^[:alnum:]]+', '', 'g')) AS formatting_key
    FROM supplier_rows
    GROUP BY supplier
)
SELECT
    formatting_key,
    string_agg(
        format('%s [%s; n=%s]', supplier, sources, occurrences),
        E'\n  ' ORDER BY occurrences DESC, supplier
    ) AS variants,
    sum(occurrences) AS total_occurrences
FROM names
GROUP BY formatting_key
HAVING count(*) > 1
ORDER BY total_occurrences DESC, formatting_key;

-- Optional fuzzy candidate report (requires CREATE EXTENSION pg_trgm).
-- It examines the 2,000 most frequent distinct labels to keep the review query
-- bounded on large datasets. Never apply its output without reviewing the exact
-- supplier identities.
WITH supplier_rows AS (
    SELECT supplier FROM mp_contract_expenses
    UNION ALL SELECT supplier FROM mp_hospitality_expense_items
    UNION ALL SELECT supplier FROM officer_contract_expenses
    UNION ALL SELECT supplier FROM administration_contract_suppliers
    UNION ALL SELECT supplier FROM administration_hospitality_suppliers
), names AS (
    SELECT
        supplier,
        count(*) AS occurrences,
        lower(regexp_replace(translate(
            supplier,
            'ÀÁÂÃÄÅàáâãäåÈÉÊËèéêëÌÍÎÏìíîïÒÓÔÕÖòóôõöÙÚÛÜùúûüÇçŒœ',
            'AAAAAAaaaaaaEEEEeeeeIIIIiiiiOOOOOoooooUUUUuuuuCCOEoe'
        ), '[^[:alnum:]]+', '', 'g')) AS formatting_key
    FROM supplier_rows
    GROUP BY supplier
), frequent_names AS (
    SELECT *
    FROM names
    WHERE occurrences >= 2
      AND length(supplier) >= 6
    ORDER BY occurrences DESC, supplier
    LIMIT 2000
), pairs AS (
    SELECT
        left_name.supplier AS supplier_a,
        left_name.occurrences AS occurrences_a,
        right_name.supplier AS supplier_b,
        right_name.occurrences AS occurrences_b,
        similarity(lower(left_name.supplier), lower(right_name.supplier)) AS similarity
    FROM frequent_names AS left_name
    JOIN frequent_names AS right_name
      ON left_name.supplier < right_name.supplier
     AND left_name.formatting_key <> right_name.formatting_key
     AND lower(left_name.supplier) % lower(right_name.supplier)
)
SELECT
    supplier_a,
    occurrences_a,
    supplier_b,
    occurrences_b,
    round(similarity::NUMERIC, 3) AS similarity
FROM pairs
WHERE similarity >= 0.72
ORDER BY similarity DESC, (occurrences_a + occurrences_b) DESC, supplier_a, supplier_b;