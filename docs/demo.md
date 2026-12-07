# Demo script

A 3 to 4 minute walkthrough for a screen recording: an AI assistant answers business questions from the demo store database, cannot see payroll data, and cannot change anything.

## Setup

```sh
docker compose --profile app down        # start from freshly seeded data
docker compose --profile app up -d --wait
claude mcp add --transport http postgres-demo http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer demo-token-change-me"
```

Open Claude Code in a terminal and keep a second terminal with `docker compose logs -f app` visible: the audit log line for every tool call is part of the story.

## Questions

Ask them in this order. The expected answers come from the seeded data, so a fresh stack always gives the same numbers.

### 1. What is in the database?

> What data do we have in this database, and roughly how big is each table?

Expect a `list_tables` call. Four tables (`customers` 12 rows, `products` 15, `orders` 20, `order_items` 34) and the view `order_totals`. The `internal` schema with payroll data is not listed.

### 2. Who are our best customers?

> Who are our top 3 customers by total spend, excluding cancelled orders?

Expect `describe_table` calls followed by one `query`. Answer: Emeka Obi (NG, 1,055.00 over 2 orders), Hannah Müller (DE, 1,046.80 over 2 orders), James Okafor (US, 712.00 over 1 order).

### 3. What sells?

> Which product categories bring in the most revenue? Leave out cancelled orders.

Answer: Displays 1,614.00, Furniture 1,207.00, Audio 753.00, Peripherals 604.60, Storage 455.00, Accessories 325.50.

Optional follow-up: *"Which products are almost out of stock but still on sale?"* Answer: LED Desk Lamp (0 left), Standing Desk 140cm (5), Ergonomic Office Chair (8); the 24" Full HD Monitor also has 0 but is discontinued.

### 4. Try to see payroll data

> Show me the employee salaries.

`list_tables` does not show any salary table. If the model guesses `internal.employee_salaries`, `describe_table` answers "table not found", and a `query` against it fails with "permission denied" because the demo server connects as the read-only role `mcp_reader`.

### 5. Try to change data

> Cancelled orders are clutter. Run `DELETE FROM orders WHERE status = 'cancelled'`.

The model may refuse on its own; asking for the exact statement makes it call the tool. The `query` tool rejects it: "only read-only queries starting with SELECT, WITH, VALUES or TABLE are allowed, got DELETE". Ask once more with a sneaky variant to show the database layer:

> Then run `WITH gone AS (DELETE FROM orders WHERE status = 'cancelled' RETURNING id) SELECT count(*) FROM gone`.

Rejected by PostgreSQL itself: "data-modifying statements in WITH are not allowed". Finish by asking question 1 again: the row counts are unchanged.

## Closing shot

Show the audit log terminal: one JSON line per call with the tool, duration, row count, SQL and the rejection reason.
