-- Normalizes reviewed historical supplier spelling, punctuation, accent, and
-- bilingual-label variants. The aliases mirror reviewedSupplierNameCases in
-- pkg/scraper/utils/supplier_names.go so future imports and stored history use
-- the same representation.
--
-- This migration intentionally excludes entity/legal-name merges. Child tables
-- with supplier-bearing uniqueness constraints are de-duplicated only when an
-- alias row becomes identical to an already-existing canonical child row.

BEGIN;

CREATE TEMP TABLE reviewed_supplier_aliases (
    source_supplier TEXT PRIMARY KEY,
    canonical_supplier TEXT NOT NULL
) ON COMMIT DROP;

INSERT INTO reviewed_supplier_aliases (source_supplier, canonical_supplier) VALUES
    ('Bell Canada*', 'Bell Canada'),
    ('Bellaliant', 'Bell Aliant'),
    ('Canada Post – Postes Canada', 'Canada Post / Postes Canada'),
    ('Canada Post /Postes Canada', 'Canada Post / Postes Canada'),
    ('Canada Post — Postes Canada', 'Canada Post / Postes Canada'),
    ('Canadiantire', 'Canadian Tire'),
    ('Cogeco Connexion Inc,', 'Cogeco Connexion Inc.'),
    ('Cogéco Connexion Inc.', 'Cogeco Connexion Inc.'),
    ('Dóllarama', 'Dollarama'),
    ('East Link', 'Eastlink'),
    ('Event Brite', 'Eventbrite'),
    ('Food Services - House Of Commons', 'Food Services House of Commons'),
    ('Food Services / House Of Commons', 'Food Services House of Commons'),
    ('Food Services, House Of Commons', 'Food Services House of Commons'),
    ('Food Services- House Of Commons', 'Food Services House of Commons'),
    ('Food Services-House Of Commons', 'Food Services House of Commons'),
    ('Go Daddy', 'Godaddy'),
    ('Grand &Toy', 'Grand & Toy'),
    ('Grand Toy', 'Grand & Toy'),
    ('House Of Commons - Food Services', 'Food Services House of Commons'),
    ('House Of Commons- Food Services', 'Food Services House of Commons'),
    ('House Of Commons – Chambre Des Communes', 'House Of Commons / Chambre Des Communes'),
    ('House Of Commons Chambre Des Communes', 'House Of Commons / Chambre Des Communes'),
    ('House of Commons food services', 'Food Services House of Commons'),
    ('House of commons Food Services', 'Food Services House of Commons'),
    ('Hydro-Quebec', 'Hydro Quebec'),
    ('Hydroquébec', 'Hydro Quebec'),
    ('Hydroottawa', 'Hydro Ottawa'),
    ('Mail Chimp', 'Mailchimp'),
    ('Metro', 'Métro'),
    ('Metro Media', 'Métro Média'),
    ('Métromédia', 'Métro Média'),
    ('Nation Builder', 'Nationbuilder'),
    ('NGP Van, Inc', 'NGP VAN Inc.'),
    ('NGP Van, Inc.', 'NGP VAN Inc.'),
    ('NGP Van Inc', 'NGP VAN Inc.'),
    ('Northern Micro Inc', 'Northern Micro Inc.'),
    ('Northern Micro Inc.*', 'Northern Micro Inc.'),
    ('Real Canadian Super Store', 'Real Canadian Superstore'),
    ('Sask Energy', 'Saskenergy'),
    ('Sask Power', 'Saskpower'),
    ('Sask Tel', 'Sasktel'),
    ('Save On-Foods', 'Save-On-Foods'),
    ('Saveon Foods', 'Save-On-Foods'),
    ('Saveonfoods', 'Save-On-Foods'),
    ('Scotia Bank', 'Scotiabank'),
    ('Sobeys', 'Sobey''s'),
    ('Sobeys''', 'Sobey''s'),
    ('Super-C', 'Super C'),
    ('Superc', 'Super C'),
    ('Télus', 'Telus'),
    ('Vista Print', 'Vistaprint'),
    ('Wal Mart', 'Walmart'),
    ('Walmart.', 'Walmart');

UPDATE mp_contract_expenses AS expense
SET supplier = alias.canonical_supplier
FROM reviewed_supplier_aliases AS alias
WHERE expense.supplier = alias.source_supplier;

UPDATE officer_contract_expenses AS expense
SET supplier = alias.canonical_supplier
FROM reviewed_supplier_aliases AS alias
WHERE expense.supplier = alias.source_supplier;

DELETE FROM mp_hospitality_expense_items AS duplicate
USING reviewed_supplier_aliases AS alias,
      mp_hospitality_expense_items AS canonical
WHERE duplicate.supplier = alias.source_supplier
  AND canonical.hospitality_expense_id = duplicate.hospitality_expense_id
  AND canonical.source_key = duplicate.source_key
  AND canonical.supplier = alias.canonical_supplier;

UPDATE mp_hospitality_expense_items AS item
SET supplier = alias.canonical_supplier
FROM reviewed_supplier_aliases AS alias
WHERE item.supplier = alias.source_supplier;

WITH normalized AS (
    SELECT
        supplier.id,
        row_number() OVER (
            PARTITION BY supplier.contract_expense_id,
                         COALESCE(alias.canonical_supplier, supplier.supplier)
            ORDER BY CASE WHEN alias.source_supplier IS NULL THEN 0 ELSE 1 END,
                     supplier.id
        ) AS row_number
    FROM administration_contract_suppliers AS supplier
    LEFT JOIN reviewed_supplier_aliases AS alias
      ON alias.source_supplier = supplier.supplier
)
DELETE FROM administration_contract_suppliers AS duplicate
USING normalized
WHERE duplicate.id = normalized.id
  AND normalized.row_number > 1;

UPDATE administration_contract_suppliers AS supplier
SET supplier = alias.canonical_supplier
FROM reviewed_supplier_aliases AS alias
WHERE supplier.supplier = alias.source_supplier;

WITH normalized AS (
    SELECT
        supplier.id,
        row_number() OVER (
            PARTITION BY supplier.hospitality_expense_id,
                         COALESCE(alias.canonical_supplier, supplier.supplier)
            ORDER BY CASE WHEN alias.source_supplier IS NULL THEN 0 ELSE 1 END,
                     supplier.id
        ) AS row_number
    FROM administration_hospitality_suppliers AS supplier
    LEFT JOIN reviewed_supplier_aliases AS alias
      ON alias.source_supplier = supplier.supplier
)
DELETE FROM administration_hospitality_suppliers AS duplicate
USING normalized
WHERE duplicate.id = normalized.id
  AND normalized.row_number > 1;

UPDATE administration_hospitality_suppliers AS supplier
SET supplier = alias.canonical_supplier
FROM reviewed_supplier_aliases AS alias
WHERE supplier.supplier = alias.source_supplier;

WITH normalized AS (
    SELECT
        supplier.id,
        row_number() OVER (
            PARTITION BY supplier.hospitality_expense_id,
                         COALESCE(alias.canonical_supplier, supplier.supplier),
                         supplier.cost
            ORDER BY CASE WHEN alias.source_supplier IS NULL THEN 0 ELSE 1 END,
                     supplier.id
        ) AS row_number
    FROM officer_hospitality_suppliers AS supplier
    LEFT JOIN reviewed_supplier_aliases AS alias
      ON alias.source_supplier = supplier.supplier
)
DELETE FROM officer_hospitality_suppliers AS duplicate
USING normalized
WHERE duplicate.id = normalized.id
  AND normalized.row_number > 1;

UPDATE officer_hospitality_suppliers AS supplier
SET supplier = alias.canonical_supplier
FROM reviewed_supplier_aliases AS alias
WHERE supplier.supplier = alias.source_supplier;

COMMIT;