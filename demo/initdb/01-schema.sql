-- Demo schema for postgres-mcp-go: a small online store.
-- Loaded automatically by the postgres image on first start (see docker-compose.yml).

CREATE TABLE customers (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email       text        NOT NULL UNIQUE,
    full_name   text        NOT NULL,
    country     char(2)     NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE customers IS 'People who have an account in the store.';

CREATE TABLE products (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sku          text          NOT NULL UNIQUE,
    name         text          NOT NULL,
    category     text          NOT NULL,
    price        numeric(10,2) NOT NULL CHECK (price >= 0),
    stock        integer       NOT NULL DEFAULT 0 CHECK (stock >= 0),
    discontinued boolean       NOT NULL DEFAULT false
);
COMMENT ON TABLE products IS 'Catalog of items for sale.';

CREATE TYPE order_status AS ENUM ('pending', 'paid', 'shipped', 'delivered', 'cancelled');

CREATE TABLE orders (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    customer_id  bigint       NOT NULL REFERENCES customers (id),
    status       order_status NOT NULL DEFAULT 'pending',
    placed_at    timestamptz  NOT NULL DEFAULT now(),
    shipped_at   timestamptz,
    note         text
);
COMMENT ON TABLE orders IS 'Purchases placed by customers.';
CREATE INDEX orders_customer_id_idx ON orders (customer_id);

CREATE TABLE order_items (
    order_id    bigint        NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    product_id  bigint        NOT NULL REFERENCES products (id),
    quantity    integer       NOT NULL CHECK (quantity > 0),
    unit_price  numeric(10,2) NOT NULL CHECK (unit_price >= 0),
    PRIMARY KEY (order_id, product_id)
);
COMMENT ON TABLE order_items IS 'Line items of an order, with the price paid at purchase time.';
CREATE INDEX order_items_product_id_idx ON order_items (product_id);

CREATE VIEW order_totals AS
SELECT o.id AS order_id,
       o.customer_id,
       o.status,
       o.placed_at,
       sum(oi.quantity * oi.unit_price)::numeric(12,2) AS total
FROM orders o
JOIN order_items oi ON oi.order_id = o.id
GROUP BY o.id;
COMMENT ON VIEW order_totals IS 'Order value computed from its line items.';

-- A schema holding sensitive data that must stay hidden from AI clients unless
-- it is explicitly allowed through PGMCP_ALLOWED_SCHEMAS.
CREATE SCHEMA internal;

CREATE TABLE internal.employee_salaries (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    employee_name  text          NOT NULL,
    annual_salary  numeric(12,2) NOT NULL
);
COMMENT ON TABLE internal.employee_salaries IS 'Confidential payroll data.';
