-- Schema smoke test. Run after migrations + seed:
--   docker compose exec -T db psql -U easyvege -d easyvege -v ON_ERROR_STOP=1 -f /dev/stdin < backend/scripts/smoke_test.sql
-- Everything runs in a transaction that is rolled back, so it leaves no data behind.
BEGIN;

-- 1. Seed loaded: 3 products, 9 batches, 9 restock ledger rows
DO $$ BEGIN
  ASSERT (SELECT count(*) FROM products) = 3, 'expected 3 products';
  ASSERT (SELECT count(*) FROM batches) = 9, 'expected 9 batches';
  ASSERT (SELECT count(*) FROM stock_ledger WHERE reason = 'restock') = 9, 'expected 9 restock rows';
END $$;

-- 2. FEFO order for Tomato skips the expired batch and picks the 25kg (sooner expiry) first
DO $$ DECLARE first_qty numeric; BEGIN
  SELECT b.quantity_remaining INTO first_qty
  FROM batches b JOIN products p ON p.id = b.product_id
  WHERE p.name = 'Tomato' AND b.quantity_remaining > 0 AND b.expiry_date >= CURRENT_DATE
  ORDER BY b.expiry_date, b.id LIMIT 1;
  ASSERT first_qty = 25, 'FEFO should pick the 25kg Tomato batch first, got ' || first_qty;
END $$;

-- 3. Constraints reject bad data
DO $$ BEGIN
  BEGIN UPDATE batches SET quantity_remaining = -1 WHERE id = (SELECT min(id) FROM batches);
        RAISE EXCEPTION 'negative stock was accepted';
  EXCEPTION WHEN check_violation THEN NULL; END;

  INSERT INTO orders (company_name, idempotency_key) VALUES ('Test Co', 'smoke-key');
  BEGIN INSERT INTO orders (company_name, idempotency_key) VALUES ('Test Co', 'smoke-key');
        RAISE EXCEPTION 'duplicate idempotency_key was accepted';
  EXCEPTION WHEN unique_violation THEN NULL; END;

  BEGIN INSERT INTO orders (company_name, idempotency_key, status) VALUES ('X', 'k2', 'shipped');
        RAISE EXCEPTION 'bad status was accepted';
  EXCEPTION WHEN check_violation THEN NULL; END;

  BEGIN INSERT INTO stock_ledger (product_id, batch_id, change_amount, reason)
        SELECT product_id, id, 5, 'sale' FROM batches LIMIT 1;
        RAISE EXCEPTION 'positive sale without order was accepted';
  EXCEPTION WHEN check_violation THEN NULL; END;

  BEGIN INSERT INTO stock_ledger (product_id, batch_id, change_amount, reason)
        SELECT (SELECT max(id) FROM products), (SELECT min(id) FROM batches), 1, 'restock';
        RAISE EXCEPTION 'batch/product mismatch was accepted';
  EXCEPTION WHEN foreign_key_violation THEN NULL; END;

  ASSERT (SELECT expires_at - created_at FROM orders WHERE idempotency_key = 'smoke-key') = INTERVAL '3 days',
         'expires_at should default to created_at + 3 days';
END $$;

ROLLBACK;
\echo 'smoke test passed'
