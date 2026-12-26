USE NS silphium DB main;

-- Workspace is a project container with optional directory binding.
-- Unbound workspaces are chat-only; bound workspaces can run agents.
DEFINE TABLE IF NOT EXISTS workspace SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS name ON workspace TYPE string DEFAULT '新工作区';
DEFINE FIELD IF NOT EXISTS path ON workspace TYPE option<string>;
DEFINE FIELD IF NOT EXISTS created_at ON workspace TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON workspace TYPE datetime DEFAULT time::now();

-- Add workspace reference and path to session.
DEFINE FIELD IF NOT EXISTS workspace ON session TYPE option<record<workspace>>;
DEFINE FIELD IF NOT EXISTS path ON session TYPE option<string>;
