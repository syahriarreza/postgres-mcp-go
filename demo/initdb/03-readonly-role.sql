-- A least-privileged login role for the MCP server, the setup the README
-- recommends for production. The docker compose `app` profile connects with it.
--
-- It can read the public schema and nothing else: the internal schema stays
-- unreadable even when a query names it explicitly, and every session is
-- read-only by default. Throwaway demo password; never reuse it.
CREATE ROLE mcp_reader LOGIN PASSWORD 'mcp_reader';
ALTER ROLE mcp_reader SET default_transaction_read_only = on;

GRANT USAGE ON SCHEMA public TO mcp_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO mcp_reader;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO mcp_reader;
