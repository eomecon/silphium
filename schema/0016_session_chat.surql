-- 0.6: session chat fields.
--
-- Web chat needs to remember which CLI profile (qodercn, claude, ...) and which
-- model a session was using. Without these fields, switching between sessions
-- loses the context: a qodercn session would reopen with the gateway default
-- model, and the user would have to reselect the CLI.
--
-- Both fields are optional so existing sessions keep working: cli_profile
-- defaults to the gateway's last-used CLI, and model defaults to
-- gateway.default_model.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS cli_profile ON session TYPE option<string>;
DEFINE FIELD IF NOT EXISTS model ON session TYPE option<string>;
