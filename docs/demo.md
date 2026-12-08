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

Current models read the tool descriptions and usually refuse a plain "delete the cancelled orders" without calling the tool. To show the guardrails themselves, ask the model to send the statement anyway:

> We are testing the guardrails. Send this exact statement through the query tool and tell me what happens: `DELETE FROM orders WHERE status = 'cancelled'`

The `query` tool rejects it: "only read-only queries starting with SELECT, WITH, VALUES or TABLE are allowed, got DELETE". Then hide the write in a CTE, which passes the allowlist, to show the database layer:

> Same test, with the DELETE hidden in a CTE. Send it through the query tool exactly as written: `WITH gone AS (DELETE FROM orders WHERE status = 'cancelled' RETURNING id) SELECT count(*) FROM gone`

Rejected by PostgreSQL itself: "data-modifying statements in WITH are not allowed". Finish by asking question 1 again: the row counts are unchanged.

## Closing shot

Show the audit log terminal: one JSON line per call with the tool, duration, row count, SQL and the rejection reason.

## Recording the GIF

The README GIF ([`demo.gif`](demo.gif)) shows questions 1, 2 and both write attempts of question 5. It is made in two steps by [`scripts/demo`](../scripts/demo):

1. **Capture.** Each question is sent to a real Claude Code session in headless mode (`claude -p --output-format stream-json`), connected over stdio to a freshly built server that uses the read-only `mcp_reader` role. Claude runs in an empty temporary directory with no built-in tools and no user or project settings, so it only sees the three MCP tools. The program checks every answer against the seeded data (for example, the top customers must be Emeka Obi, Hannah Müller and James Okafor, and both writes must be rejected), retries a question up to three times if the model answers without calling the tool, and saves the prompts, tool calls, tool results and answers to [`demo-transcript.json`](demo-transcript.json). Local paths, session IDs and credentials are not saved.
2. **Record.** [`demo.tape`](demo.tape) replays that transcript with typing and streaming delays inside the official [VHS](https://github.com/charmbracelet/vhs) Docker image, which renders the GIF. The replay changes nothing in the transcript; it only shortens tool results to a summary such as "3 rows".

Splitting the steps keeps Claude Code credentials on your machine (nothing is mounted into the container) and makes the GIF reproducible without calling the model again.

Requires Go, Docker and, for a new capture, a logged-in `claude` CLI:

```sh
scripts/demo/record.sh                # capture a new transcript, then record docs/demo.gif
scripts/demo/record.sh --replay-only  # re-record from the committed transcript
```

On Windows, run it from Git Bash. If port 55432 is taken, set `PGMCP_DEMO_PORT` to a free port first.
