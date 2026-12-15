-- EasyVege schema v1
-- Quantities are NUMERIC(12,3) so both "kg" (2.5) and "piece"/"bunch" (12) units work.

BEGIN;

-- ---------------------------------------------------------------------------
-- products: the catalogue of vegetables
-- ---------------------------------------------------------------------------
CREATE TABLE products (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        TEXT        NOT NULL CHECK (btrim(name) <> ''),
    unit        TEXT        NOT NULL CHECK (btrim(unit) <> ''),   -- e.g. 'kg', 'bunch', 'piece'
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX products_name_lower_uq ON products (lower(name));

-- ---------------------------------------------------------------------------
-- batches: each delivery of a product, with its own expiry date (FEFO source)
-- ---------------------------------------------------------------------------
CREATE TABLE batches (
    id                  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    product_id          BIGINT        NOT NULL REFERENCES products (id) ON DELETE RESTRICT,
    quantity_initial    NUMERIC(12,3) NOT NULL CHECK (quantity_initial > 0),
    quantity_remaining  NUMERIC(12,3) NOT NULL,
    arrival_date        DATE          NOT NULL DEFAULT CURRENT_DATE,
    expiry_date         DATE          NOT NULL,
    created_at          TIMESTAMPTZ   NOT NULL DEFAULT now(),

    CONSTRAINT batches_quantity_remaining_nonneg CHECK (quantity_remaining >= 0),
    CONSTRAINT batches_quantity_remaining_le_initial CHECK (quantity_remaining <= quantity_initial),
    CONSTRAINT batches_expiry_after_arrival CHECK (expiry_date >= arrival_date),
    -- lets stock_ledger enforce that its (batch_id, product_id) pair is consistent
    CONSTRAINT batches_id_product_uq UNIQUE (id, product_id)
);

-- FEFO lookup: "batches of product X that still have stock, soonest expiry first"
CREATE INDEX batches_fefo_idx
    ON batches (product_id, expiry_date, id)
    WHERE quantity_remaining > 0;

-- ---------------------------------------------------------------------------
-- orders: one customer order (customers are companies, no accounts)
-- UUID id so order links shared with customers are not guessable.
-- ---------------------------------------------------------------------------
CREATE TABLE orders (
    id               UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    company_name     TEXT          NOT NULL CHECK (btrim(company_name) <> ''),
    status           TEXT          NOT NULL DEFAULT 'active'
                                   CHECK (status IN ('active', 'expired', 'deleted')),
    idempotency_key  TEXT          NOT NULL UNIQUE CHECK (btrim(idempotency_key) <> ''),
    total_quantity   NUMERIC(12,3) NOT NULL DEFAULT 0 CHECK (total_quantity >= 0),
    expires_at       TIMESTAMPTZ   NOT NULL DEFAULT (now() + INTERVAL '3 days'),
    created_at       TIMESTAMPTZ   NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ   NOT NULL DEFAULT now(),

    CONSTRAINT orders_expires_after_created CHECK (expires_at > created_at)
);

-- expiry sweeper: "active orders whose expires_at has passed"
CREATE INDEX orders_active_expires_idx ON orders (expires_at) WHERE status = 'active';
CREATE INDEX orders_created_at_idx     ON orders (created_at DESC);

-- ---------------------------------------------------------------------------
-- order_items: what the customer asked for (per product)
-- ---------------------------------------------------------------------------
CREATE TABLE order_items (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id    UUID          NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    product_id  BIGINT        NOT NULL REFERENCES products (id) ON DELETE RESTRICT,
    quantity    NUMERIC(12,3) NOT NULL CHECK (quantity > 0),

    CONSTRAINT order_items_order_product_uq UNIQUE (order_id, product_id)
);

CREATE INDEX order_items_product_idx ON order_items (product_id);

-- ---------------------------------------------------------------------------
-- order_allocations: which batch each order's stock actually came from.
-- Rows exist only while the stock is held by the order; on edit / delete /
-- expiry the backend adds quantity back to each batch, writes a 'return'
-- ledger row, and removes the allocation.
-- ---------------------------------------------------------------------------
CREATE TABLE order_allocations (
    id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id  UUID          NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    batch_id  BIGINT        NOT NULL REFERENCES batches (id) ON DELETE RESTRICT,
    quantity  NUMERIC(12,3) NOT NULL CHECK (quantity > 0),

    CONSTRAINT order_allocations_order_batch_uq UNIQUE (order_id, batch_id)
);

CREATE INDEX order_allocations_batch_idx ON order_allocations (batch_id);

-- ---------------------------------------------------------------------------
-- stock_ledger: append-only history of every stock movement
-- ---------------------------------------------------------------------------
CREATE TABLE stock_ledger (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    product_id     BIGINT        NOT NULL,
    batch_id       BIGINT        NOT NULL,
    order_id       UUID          NULL REFERENCES orders (id) ON DELETE RESTRICT,
    change_amount  NUMERIC(12,3) NOT NULL CHECK (change_amount <> 0),
    reason         TEXT          NOT NULL
                                 CHECK (reason IN ('restock', 'sale', 'spoilage', 'return')),
    note           TEXT          NULL,
    created_at     TIMESTAMPTZ   NOT NULL DEFAULT now(),

    -- the batch must belong to the product recorded on the row
    CONSTRAINT stock_ledger_batch_product_fk
        FOREIGN KEY (batch_id, product_id) REFERENCES batches (id, product_id) ON DELETE RESTRICT,

    -- stock in is positive, stock out is negative
    CONSTRAINT stock_ledger_sign_matches_reason CHECK (
           (reason IN ('restock', 'return') AND change_amount > 0)
        OR (reason IN ('sale', 'spoilage')  AND change_amount < 0)
    ),

    -- sales and returns belong to an order; restocks and spoilage do not
    CONSTRAINT stock_ledger_order_matches_reason CHECK (
           (reason IN ('sale', 'return')       AND order_id IS NOT NULL)
        OR (reason IN ('restock', 'spoilage')  AND order_id IS NULL)
    )
);

CREATE INDEX stock_ledger_product_created_idx ON stock_ledger (product_id, created_at DESC);
CREATE INDEX stock_ledger_batch_idx           ON stock_ledger (batch_id);
CREATE INDEX stock_ledger_order_idx           ON stock_ledger (order_id) WHERE order_id IS NOT NULL;

COMMIT;
