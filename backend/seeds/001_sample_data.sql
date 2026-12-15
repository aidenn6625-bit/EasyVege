-- Development seed data. NOT a migration: never run this against production.
-- Dates are relative to CURRENT_DATE so the data stays useful whenever it is loaded.
--
-- FEFO test cases built in:
--   * Tomato has an EXPIRED batch that still has stock  -> allocation must skip it.
--   * Tomato and Carrot each have a batch that ARRIVED later but EXPIRES sooner
--     -> FEFO must pick it before the older batch (FIFO would get this wrong).
--   * Spinach has a small near-expiry batch -> one order should span two batches.

BEGIN;

INSERT INTO products (name, unit) VALUES
    ('Tomato',  'kg'),
    ('Carrot',  'kg'),
    ('Spinach', 'bunch');

INSERT INTO batches (product_id, quantity_initial, quantity_remaining, arrival_date, expiry_date)
SELECT p.id, b.qty, b.qty, CURRENT_DATE + b.arrival_offset, CURRENT_DATE + b.expiry_offset
FROM (VALUES
    --  product     qty     arrived  expires
    ('Tomato',    5.000,   -8,      -1),   -- expired, still has stock: must be skipped
    ('Tomato',   40.000,   -4,       6),   -- older delivery, later expiry
    ('Tomato',   25.000,   -1,       3),   -- newer delivery, sooner expiry: FEFO picks first
    ('Carrot',   60.000,   -6,      20),
    ('Carrot',   30.000,   -2,       9),   -- newer, sooner expiry: FEFO picks first
    ('Carrot',   50.000,    0,      28),
    ('Spinach',   8.000,   -3,       1),   -- tiny, expires tomorrow
    ('Spinach',  30.000,   -1,       4),
    ('Spinach',  20.000,    0,       5)
) AS b(product_name, qty, arrival_offset, expiry_offset)
JOIN products p ON p.name = b.product_name;

-- Every batch arrived via a restock, so record it in the ledger.
INSERT INTO stock_ledger (product_id, batch_id, change_amount, reason, note)
SELECT product_id, id, quantity_initial, 'restock', 'seed data'
FROM batches;

COMMIT;
