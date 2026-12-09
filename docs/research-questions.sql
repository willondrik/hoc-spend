-- Research questions for hoc-spend
--
-- Evidence-first query library for the House of Commons proactive-disclosure
-- records stored by this repository. These queries identify records and
-- patterns worth examining; they do not establish misconduct, ineligibility,
-- non-compliance, or personal benefit.
--
-- Reporting-window convention
-- ---------------------------
-- Each query begins with reporting_window. NULL values mean all loaded periods.
-- For a fiscal-year view, set fiscal_year to (for example) 2025. The House
-- fiscal year begins in April: 2025-Q4 falls in January-March 2026.
-- For a quarterly view, set both fiscal_year and fiscal_quarter.
--
-- Text-screening convention
-- -------------------------
-- Queries based on ILIKE/regular expressions are keyword screens, not official
-- House classifications. They deliberately return the exact source description
-- or purpose that triggered the result so readers can inspect the evidence.
--
-- Travel-cost convention
-- ----------------------
-- MP travel claims can list multiple travellers but expose one claim total.
-- Where an MP traveller row is shown, claim_total means the total associated
-- travel claim; it must not be presented as the cost attributable solely to
-- that traveller.


-- ============================================================================
-- 01. What "voice and data overage" charges are reported?
--
-- Public framing: Which published contract records explicitly describe voice
-- and data overage charges, and how often do they occur by MP?
--
-- This is intentionally narrow: it requires both an overage term and either a
-- voice/phone/telephone term or a data/mobile/cellular term. The returned
-- description is the House source text; the category is not used as proof that
-- a charge is an overage.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
), overage_records AS (
    SELECT
        report.fiscal_year,
        report.fiscal_quarter,
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency,
        affiliation.province,
        affiliation.caucus,
        expense.supplier,
        expense.description,
        expense.category,
        expense.expense_date,
        expense.total,
        expense.is_refunded,
        expense.source_url
    FROM mp_contract_expenses AS expense
    JOIN report_subjects AS subject ON subject.id = expense.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
      AND expense.description ~* 'overage|over-limit|over limit'
      AND expense.description ~* 'voice|phone|telephone|data|mobile|cellular'
)
SELECT
    *,
    count(*) OVER (PARTITION BY mp_name, constituency) AS matching_record_count_for_mp,
    sum(total) OVER (PARTITION BY mp_name, constituency) AS matching_total_for_mp
FROM overage_records
ORDER BY total DESC, fiscal_year DESC, fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 02. Which MPs repeatedly report explicit voice/data overage charges?
--
-- Public framing: Are explicitly described voice/data overage charges isolated
-- entries or repeated across reporting periods? Results include the number of
-- matching source rows and distinct reporting periods, not an allegation about
-- why the charges occurred.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
), matching_expenses AS (
    SELECT
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency,
        affiliation.province,
        affiliation.caucus,
        report.fiscal_year,
        report.fiscal_quarter,
        expense.total,
        expense.is_refunded
    FROM mp_contract_expenses AS expense
    JOIN report_subjects AS subject ON subject.id = expense.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
      AND expense.description ~* 'overage|over-limit|over limit'
      AND expense.description ~* 'voice|phone|telephone|data|mobile|cellular'
)
SELECT
    mp_name,
    constituency,
    province,
    caucus,
    count(*) AS matching_charge_count,
    count(DISTINCT (fiscal_year, fiscal_quarter)) AS reporting_period_count,
    sum(total) AS total_reported_amount,
    sum(total) FILTER (WHERE NOT is_refunded) AS non_refunded_reported_amount,
    min(fiscal_year * 10 + fiscal_quarter) AS first_matching_period_key,
    max(fiscal_year * 10 + fiscal_quarter) AS last_matching_period_key
FROM matching_expenses
GROUP BY mp_name, constituency, province, caucus
HAVING count(*) > 1
ORDER BY matching_charge_count DESC, total_reported_amount DESC, mp_name;


-- ============================================================================
-- 03. What broader mobile, phone, data, roaming, and telecommunications charges
--     are disclosed?
--
-- Public framing: Which source descriptions match communications-service terms,
-- and how much do they represent? This is a broad discovery screen: it includes
-- normal service charges as well as potential overages and must not be labeled
-- "overage spending" without examining description.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', person.first_name, person.last_name) AS mp_name,
    affiliation.constituency,
    affiliation.province,
    affiliation.caucus,
    expense.supplier,
    expense.description,
    expense.category,
    expense.expense_date,
    expense.total,
    expense.is_refunded,
    expense.source_url
FROM mp_contract_expenses AS expense
JOIN report_subjects AS subject ON subject.id = expense.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS person ON person.id = mps.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND expense.description ~* 'telecom|telephone|phone|cellular|mobile|voice|data|roaming|long distance'
ORDER BY expense.total DESC, report.fiscal_year DESC, report.fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 04. Which travel records are described as family-related in the published
--     traveller purpose?
--
-- Public framing: What does the published traveller-purpose text say about trips
-- mentioning family or reunification? A text match does not itself establish
-- the traveller's family relationship. Traveller type is returned separately.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', mp_person.first_name, mp_person.last_name) AS mp_name,
    affiliation.constituency,
    affiliation.province,
    affiliation.caucus,
    traveller.traveller_type,
    concat_ws(' ', traveller_person.first_name, traveller_person.last_name) AS named_traveller,
    traveller.purpose AS published_traveller_purpose,
    traveller.travel_date,
    traveller.departure_city,
    traveller.destination_city,
    traveller.transportation_mode,
    traveller.travel_class,
    travel.claim,
    travel.period_start,
    travel.period_end,
    travel.transportation_cost,
    travel.accommodation_cost,
    travel.meals_and_incidentals_cost,
    travel.total_cost AS associated_claim_total,
    travel.regular_flight_points,
    travel.special_flight_points,
    travel.usa_flight_points,
    travel.is_duplicate,
    travel.is_refunded,
    travel.source_url
FROM mp_travelers AS traveller
JOIN mp_travel_expenses AS travel ON travel.id = traveller.travel_expense_id
JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS mp_person ON mp_person.id = mps.person_id
LEFT JOIN people AS traveller_person ON traveller_person.id = traveller.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND traveller.purpose ~* 'family|reunit|reunion'
ORDER BY associated_claim_total DESC, report.fiscal_year DESC, report.fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 05. How much is associated with designated-traveller records whose published
--     purpose mentions family or reunification?
--
-- Public framing: Which MP travel records combine the House's "Designated
-- Traveller" role label with a family/reunification text match? "Designated
-- Traveller" is a source role label, not a named person. Claim totals may cover
-- more than one traveller, so the amount is not allocated to one traveller.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
), qualifying_records AS (
    SELECT
        report.fiscal_year,
        report.fiscal_quarter,
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency,
        affiliation.province,
        affiliation.caucus,
        traveller.purpose AS published_traveller_purpose,
        traveller.departure_city,
        traveller.destination_city,
        traveller.transportation_mode,
        travel.total_cost AS associated_claim_total,
        travel.transportation_cost,
        travel.accommodation_cost,
        travel.meals_and_incidentals_cost,
        travel.regular_flight_points,
        travel.special_flight_points,
        travel.usa_flight_points,
        travel.is_duplicate,
        travel.is_refunded,
        travel.source_url
    FROM mp_travelers AS traveller
    JOIN mp_travel_expenses AS travel ON travel.id = traveller.travel_expense_id
    JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
      AND lower(trim(traveller.traveller_type)) = 'designated traveller'
      AND traveller.purpose ~* 'family|reunit|reunion'
)
SELECT
    *,
    count(*) OVER (PARTITION BY mp_name, constituency) AS qualifying_record_count_for_mp,
    sum(associated_claim_total) OVER (PARTITION BY mp_name, constituency) AS associated_claim_total_for_mp
FROM qualifying_records
ORDER BY associated_claim_total DESC, fiscal_year DESC, fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 06. Which designated-traveller travel records have the largest associated
--     claim totals?
--
-- Public framing: How are the largest claims associated with the source's
-- designated-traveller role described? This is not restricted to family text;
-- it supplies the exact purpose and full claim context for review.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', person.first_name, person.last_name) AS mp_name,
    affiliation.constituency,
    affiliation.province,
    affiliation.caucus,
    traveller.purpose AS published_traveller_purpose,
    traveller.travel_date,
    traveller.departure_city,
    traveller.destination_city,
    traveller.transportation_mode,
    travel.claim,
    travel.period_start,
    travel.period_end,
    travel.transportation_cost,
    travel.accommodation_cost,
    travel.meals_and_incidentals_cost,
    travel.total_cost AS associated_claim_total,
    travel.is_duplicate,
    travel.is_refunded,
    travel.source_url
FROM mp_travelers AS traveller
JOIN mp_travel_expenses AS travel ON travel.id = traveller.travel_expense_id
JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS person ON person.id = mps.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND lower(trim(traveller.traveller_type)) = 'designated traveller'
ORDER BY associated_claim_total DESC, report.fiscal_year DESC, report.fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 07. Which family-related traveller-purpose records contain evidence of air
--     travel?
--
-- Public framing: Among family/reunification text matches, which records expose
-- either Air as the transportation mode or non-zero disclosed flight points?
-- This avoids calling every family-related record a flight.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', person.first_name, person.last_name) AS mp_name,
    affiliation.constituency,
    traveller.traveller_type,
    traveller.purpose AS published_traveller_purpose,
    traveller.departure_city,
    traveller.destination_city,
    traveller.transportation_mode,
    travel.transportation_cost,
    travel.total_cost AS associated_claim_total,
    travel.regular_flight_points,
    travel.special_flight_points,
    travel.usa_flight_points,
    travel.is_refunded,
    travel.source_url
FROM mp_travelers AS traveller
JOIN mp_travel_expenses AS travel ON travel.id = traveller.travel_expense_id
JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS person ON person.id = mps.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND traveller.purpose ~* 'family|reunit|reunion'
  AND (
      traveller.transportation_mode ~* '^air$'
      OR travel.regular_flight_points <> 0
      OR travel.special_flight_points <> 0
      OR travel.usa_flight_points <> 0
  )
ORDER BY associated_claim_total DESC, report.fiscal_year DESC, report.fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 08. What is the cost of a second residence in Ottawa?
--
-- Public framing: Which contract and travel records explicitly mention Ottawa
-- accommodation, hotels, rent, or a residence? This is an evidence screen, not
-- proof that any property was a second residence. It intentionally returns raw
-- source text and separates contracts from travel claims.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
), contract_matches AS (
    SELECT
        report.fiscal_year,
        report.fiscal_quarter,
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency,
        'contract'::TEXT AS record_type,
        expense.description AS published_text,
        expense.supplier,
        expense.total AS reported_amount,
        expense.is_refunded,
        expense.source_url
    FROM mp_contract_expenses AS expense
    JOIN report_subjects AS subject ON subject.id = expense.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
      AND expense.description ~* 'ottawa'
      AND expense.description ~* 'accommodation|hotel|residence|rent|lease'
), travel_matches AS (
    SELECT
        report.fiscal_year,
        report.fiscal_quarter,
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency,
        'travel'::TEXT AS record_type,
        concat_ws(' | ', traveller.purpose, traveller.departure_city, traveller.destination_city) AS published_text,
        NULL::TEXT AS supplier,
        travel.accommodation_cost AS reported_amount,
        travel.is_refunded,
        travel.source_url
    FROM mp_travel_expenses AS travel
    JOIN mp_travelers AS traveller ON traveller.travel_expense_id = travel.id
    JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
      AND (traveller.departure_city ~* 'ottawa' OR traveller.destination_city ~* 'ottawa')
      AND travel.accommodation_cost > 0
)
SELECT *
FROM contract_matches
UNION ALL
SELECT *
FROM travel_matches
ORDER BY reported_amount DESC, fiscal_year DESC, fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 09. Which travel claims have accommodation costs that make up the largest
--     share of the reported claim total?
--
-- Public framing: Where is accommodation the largest component of an MP travel
-- claim? This ranks composition, not eligibility. Zero/negative totals are
-- excluded to prevent invalid percentages; refund and duplicate flags remain.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', person.first_name, person.last_name) AS mp_name,
    affiliation.constituency,
    affiliation.province,
    affiliation.caucus,
    travel.period_start,
    travel.period_end,
    travel.claim,
    travel.transportation_cost,
    travel.accommodation_cost,
    travel.meals_and_incidentals_cost,
    travel.total_cost,
    round(100 * travel.accommodation_cost / NULLIF(travel.total_cost, 0), 1) AS accommodation_share_percent,
    travel.is_duplicate,
    travel.is_refunded,
    travel.source_url
FROM mp_travel_expenses AS travel
JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS person ON person.id = mps.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND travel.total_cost > 0
  AND travel.accommodation_cost > 0
ORDER BY accommodation_share_percent DESC, travel.accommodation_cost DESC, mp_name;


-- ============================================================================
-- 10. Which travel claims disclose flight points alongside public travel costs?
--
-- Public framing: What flight-point fields appear on disclosed MP travel claims,
-- and what costs are associated with those claims? Points do not have a dollar
-- value in this database and should not be presented as personal benefit.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', person.first_name, person.last_name) AS mp_name,
    affiliation.constituency,
    affiliation.province,
    affiliation.caucus,
    travel.period_start,
    travel.period_end,
    travel.claim,
    travel.transportation_cost,
    travel.accommodation_cost,
    travel.meals_and_incidentals_cost,
    travel.total_cost,
    travel.regular_flight_points,
    travel.special_flight_points,
    travel.usa_flight_points,
    travel.is_duplicate,
    travel.is_refunded,
    travel.source_url
FROM mp_travel_expenses AS travel
JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS person ON person.id = mps.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND (
      travel.regular_flight_points <> 0
      OR travel.special_flight_points <> 0
      OR travel.usa_flight_points <> 0
  )
ORDER BY travel.total_cost DESC, report.fiscal_year DESC, report.fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 11. Which hospitality events have the highest reported cost per attendee?
--
-- Public framing: Which events have the highest reported cost per attendee, and
-- what did the source say their purpose and attendance were? A reported value of
-- zero is excluded because it can mean attendance was missing, not that an event
-- was free.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', person.first_name, person.last_name) AS mp_name,
    affiliation.constituency,
    affiliation.province,
    affiliation.caucus,
    hospitality.expense_date,
    hospitality.location,
    hospitality.purpose AS published_purpose,
    hospitality.event_type,
    hospitality.attendance,
    hospitality.total_cost,
    hospitality.cost_per_person,
    hospitality.is_refunded,
    hospitality.source_url
FROM mp_hospitality_expenses AS hospitality
JOIN report_subjects AS subject ON subject.id = hospitality.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS person ON person.id = mps.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND hospitality.attendance > 0
  AND hospitality.cost_per_person > 0
ORDER BY hospitality.cost_per_person DESC, hospitality.total_cost DESC, mp_name;


-- ============================================================================
-- 12. Which high-cost hospitality records lack a reported attendee count?
--
-- Public framing: Where might published context be incomplete for costly events?
-- Attendance = 0 represents absent/non-positive source attendance in this
-- schema; it does not mean the event had zero attendees.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    report.fiscal_year,
    report.fiscal_quarter,
    concat_ws(' ', person.first_name, person.last_name) AS mp_name,
    affiliation.constituency,
    affiliation.province,
    affiliation.caucus,
    hospitality.expense_date,
    hospitality.location,
    hospitality.purpose AS published_purpose,
    hospitality.event_type,
    hospitality.attendance,
    hospitality.total_cost,
    hospitality.is_refunded,
    hospitality.source_url
FROM mp_hospitality_expenses AS hospitality
JOIN report_subjects AS subject ON subject.id = hospitality.report_subject_id
JOIN disclosure_reports AS report ON report.id = subject.report_id
JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
JOIN mps ON mps.id = affiliation.mp_id
JOIN people AS person ON person.id = mps.person_id
CROSS JOIN reporting_window AS window
WHERE report.domain = 'mp'
  AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
  AND hospitality.attendance = 0
ORDER BY hospitality.total_cost DESC, report.fiscal_year DESC, report.fiscal_quarter DESC, mp_name;


-- ============================================================================
-- 13. Which suppliers receive the most repeated MP contract payments?
--
-- Public framing: How concentrated are disclosed MP contract payments among
-- recurring suppliers? Repetition can reflect routine services, so this is a
-- concentration measure, not evidence of preferential treatment.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
), contract_rows AS (
    SELECT
        expense.supplier,
        expense.category,
        expense.total,
        expense.is_refunded,
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency
    FROM mp_contract_expenses AS expense
    JOIN report_subjects AS subject ON subject.id = expense.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
)
SELECT
    supplier,
    category,
    count(*) AS payment_record_count,
    count(DISTINCT (mp_name, constituency)) AS mp_office_count,
    sum(total) AS reported_total,
    sum(total) FILTER (WHERE NOT is_refunded) AS non_refunded_reported_total
FROM contract_rows
GROUP BY supplier, category
ORDER BY reported_total DESC, payment_record_count DESC, supplier;


-- ============================================================================
-- 14. Which MP contracts are explicitly classified as advertising, compared
--     with the constituency advertising-account allocation?
--
-- Public framing: How do strictly classified advertising contracts compare with
-- the latest available annual advertising-expense account allocation? The two
-- values have different meanings and dates: contract rows are actual disclosed
-- entries, while the budget table is an annual allocation. Do not treat this as
-- a balance or compliance calculation.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
), latest_budget_snapshot AS (
    SELECT max(fiscal_year) AS fiscal_year
    FROM member_office_budget_snapshots
), advertising_contracts AS (
    SELECT
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency,
        affiliation.province,
        affiliation.caucus,
        sum(expense.total) AS disclosed_advertising_contract_total,
        count(*) AS disclosed_advertising_contract_count
    FROM mp_contract_expenses AS expense
    JOIN report_subjects AS subject ON subject.id = expense.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
      AND expense.category = 'advertising'
    GROUP BY mp_name, affiliation.constituency, affiliation.province, affiliation.caucus
)
SELECT
    contracts.mp_name,
    contracts.constituency,
    contracts.province,
    contracts.caucus,
    contracts.disclosed_advertising_contract_count,
    contracts.disclosed_advertising_contract_total,
    snapshot.fiscal_year AS budget_snapshot_year,
    budget.advertising_expenses_account,
    budget.total_member_operating_budget,
    snapshot.source_url AS budget_source_url
FROM advertising_contracts AS contracts
LEFT JOIN member_office_budget_snapshots AS snapshot
    ON snapshot.fiscal_year = (SELECT fiscal_year FROM latest_budget_snapshot)
LEFT JOIN member_office_budgets AS budget
    ON budget.snapshot_id = snapshot.id
   AND budget.constituency = contracts.constituency
ORDER BY contracts.disclosed_advertising_contract_total DESC, contracts.mp_name;


-- ============================================================================
-- 15. Which MPs' disclosed travel spending is largest relative to the latest
--     available annual constituency operating-budget allocation?
--
-- Public framing: How does cumulative disclosed travel compare with the latest
-- annual operating-budget allocation for the same constituency? This is context,
-- not a spending-limit test: periods and budget snapshots need not align, and
-- budget allocations are not equivalent to actual spend.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
), latest_budget_snapshot AS (
    SELECT max(fiscal_year) AS fiscal_year
    FROM member_office_budget_snapshots
), travel_totals AS (
    SELECT
        concat_ws(' ', person.first_name, person.last_name) AS mp_name,
        affiliation.constituency,
        affiliation.province,
        affiliation.caucus,
        sum(travel.total_cost) AS disclosed_travel_total,
        count(*) AS travel_claim_count
    FROM mp_travel_expenses AS travel
    JOIN report_subjects AS subject ON subject.id = travel.report_subject_id
    JOIN disclosure_reports AS report ON report.id = subject.report_id
    JOIN mp_affiliations AS affiliation ON affiliation.id = subject.mp_affiliation_id
    JOIN mps ON mps.id = affiliation.mp_id
    JOIN people AS person ON person.id = mps.person_id
    CROSS JOIN reporting_window AS window
    WHERE report.domain = 'mp'
      AND (window.fiscal_year IS NULL OR report.fiscal_year = window.fiscal_year)
      AND (window.fiscal_quarter IS NULL OR report.fiscal_quarter = window.fiscal_quarter)
    GROUP BY mp_name, affiliation.constituency, affiliation.province, affiliation.caucus
)
SELECT
    travel.mp_name,
    travel.constituency,
    travel.province,
    travel.caucus,
    travel.travel_claim_count,
    travel.disclosed_travel_total,
    snapshot.fiscal_year AS budget_snapshot_year,
    budget.total_member_operating_budget,
    round(100 * travel.disclosed_travel_total / NULLIF(budget.total_member_operating_budget, 0), 2) AS travel_as_percent_of_latest_budget,
    snapshot.source_url AS budget_source_url
FROM travel_totals AS travel
LEFT JOIN member_office_budget_snapshots AS snapshot
    ON snapshot.fiscal_year = (SELECT fiscal_year FROM latest_budget_snapshot)
LEFT JOIN member_office_budgets AS budget
    ON budget.snapshot_id = snapshot.id
   AND budget.constituency = travel.constituency
ORDER BY travel_as_percent_of_latest_budget DESC NULLS LAST, travel.disclosed_travel_total DESC, travel.mp_name;


-- ============================================================================
-- 16. Which summary and detailed source records do not reconcile?
--
-- Public framing: Which MP and Officer disclosures have a difference between
-- the published summary total and the aggregate parsed detail rows? A mismatch
-- can reflect source structure, a source correction, or parser coverage; it is
-- a data-quality/review lead, not a financial finding.
WITH reporting_window AS (
    SELECT NULL::INTEGER AS fiscal_year, NULL::SMALLINT AS fiscal_quarter
)
SELECT
    reconciliation.domain,
    reconciliation.fiscal_year,
    reconciliation.fiscal_quarter,
    reconciliation.subject_kind,
    concat_ws(' ', reconciliation.first_name, reconciliation.last_name) AS subject_name,
    reconciliation.constituency,
    reconciliation.role,
    reconciliation.contract_summary_total,
    reconciliation.contract_detail_total,
    reconciliation.contract_delta,
    reconciliation.hospitality_summary_total,
    reconciliation.hospitality_detail_total,
    reconciliation.hospitality_delta,
    reconciliation.travel_summary_total,
    reconciliation.travel_detail_total,
    reconciliation.travel_delta,
    reconciliation.contract_mismatch,
    reconciliation.hospitality_mismatch,
    reconciliation.travel_mismatch
FROM report_subject_expense_reconciliation AS reconciliation
CROSS JOIN reporting_window AS window
WHERE (window.fiscal_year IS NULL OR reconciliation.fiscal_year = window.fiscal_year)
  AND (window.fiscal_quarter IS NULL OR reconciliation.fiscal_quarter = window.fiscal_quarter)
  AND (
      reconciliation.contract_mismatch
      OR reconciliation.hospitality_mismatch
      OR reconciliation.travel_mismatch
  )
ORDER BY reconciliation.fiscal_year DESC, reconciliation.fiscal_quarter DESC, subject_name;