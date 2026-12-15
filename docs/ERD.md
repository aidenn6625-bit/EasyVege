# EasyVege — Entity Relationship Diagram

Source of truth: `backend/migrations/000001_init_schema.up.sql`.

```mermaid
erDiagram
    products ||--o{ batches           : "is delivered as"
    products ||--o{ order_items       : "is requested in"
    products ||--o{ stock_ledger      : "has movements"
    batches  ||--o{ order_allocations : "supplies"
    batches  ||--o{ stock_ledger      : "has movements"
    orders   ||--o{ order_items       : "requests"
    orders   ||--o{ order_allocations : "holds stock via"
    orders   |o--o{ stock_ledger      : "causes (sale / return)"

    products {
        bigint      id PK
        text        name "unique, case-insensitive"
        text        unit "kg, bunch, piece"
        timestamptz created_at
    }

    batches {
        bigint        id PK
        bigint        product_id FK
        numeric       quantity_initial   "> 0"
        numeric       quantity_remaining ">= 0 and <= initial"
        date          arrival_date
        date          expiry_date        ">= arrival_date"
        timestamptz   created_at
    }

    orders {
        uuid        id PK
        text        company_name
        text        status          "active | expired | deleted"
        text        idempotency_key UK
        numeric     total_quantity
        timestamptz expires_at      "default created + 3 days"
        timestamptz created_at
        timestamptz updated_at
    }

    order_items {
        bigint  id PK
        uuid    order_id   FK
        bigint  product_id FK
        numeric quantity   "> 0"
    }

    order_allocations {
        bigint  id PK
        uuid    order_id FK
        bigint  batch_id FK
        numeric quantity "> 0"
    }

    stock_ledger {
        bigint      id PK
        bigint      product_id    FK
        bigint      batch_id      FK
        uuid        order_id      FK "null for restock / spoilage"
        numeric     change_amount "+ restock/return, - sale/spoilage"
        text        reason        "restock | sale | spoilage | return"
        text        note
        timestamptz created_at
    }
```

## How stock moves

| Event | `batches.quantity_remaining` | `order_allocations` | `stock_ledger` row |
|---|---|---|---|
| Restock | new batch inserted | — | `restock`, +qty, no order |
| Order placed | decreased, soonest-expiry batch first (FEFO) | one row per batch used | `sale`, −qty per batch, with order |
| Order edited | items removed and re-allocated (return, then sale) | rows rewritten | `return` rows, then `sale` rows |
| Order deleted / expired | each allocation's qty added back to its batch | rows removed | `return`, +qty per batch, with order |
| Spoilage | decreased | — | `spoilage`, −qty, no order |

## Rules the database enforces

- **No negative stock:** `CHECK (quantity_remaining >= 0)` on `batches`. An oversell fails the transaction.
- **Duplicate submits are ignored:** `orders.idempotency_key` is `UNIQUE`, so a double-clicked submit can't create two orders.
- **Ledger stays consistent:** each ledger row's `(batch_id, product_id)` must match a real batch of that product. The sign of `change_amount` must match `reason`, and only `sale` and `return` rows may carry an `order_id`.
- **History is kept:** batches and orders that the ledger references can't be hard-deleted (`ON DELETE RESTRICT`). Orders are removed by setting `status = 'deleted'`.

## FEFO query (for Stage 2)

Allocation reads this inside the order transaction. `FOR UPDATE` locks the rows so two simultaneous orders can't take the same stock. The partial index `batches_fefo_idx` serves it.

```sql
SELECT id, quantity_remaining
FROM batches
WHERE product_id = $1
  AND quantity_remaining > 0
  AND expiry_date >= CURRENT_DATE
ORDER BY expiry_date, id
FOR UPDATE;
```
