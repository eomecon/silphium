USE NS silphium DB main;

-- SDLC MCP tool registry. Enabled servers are passed to Agent CLI drivers.

DEFINE TABLE IF NOT EXISTS mcp_server SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON mcp_server TYPE string;
DEFINE FIELD IF NOT EXISTS name ON mcp_server TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON mcp_server TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS transport ON mcp_server TYPE string DEFAULT 'stdio';
DEFINE FIELD IF NOT EXISTS command ON mcp_server TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS args ON mcp_server TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS url ON mcp_server TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS env ON mcp_server TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS headers ON mcp_server TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS enabled ON mcp_server TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS created_at ON mcp_server TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON mcp_server TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS mcp_server_key ON mcp_server FIELDS key UNIQUE;
