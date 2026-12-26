-- Gateway auto-route switch/decision history, retained for 90 days.
--
-- One row per auto-routed request, for later routing analysis. One statement
-- per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE TABLE IF NOT EXISTS gateway_route_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS created_at               ON gateway_route_event TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS event_id                 ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS endpoint                 ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS requested_model          ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS intent                   ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS intent_reason            ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS estimated_tokens         ON gateway_route_event TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS has_tools                ON gateway_route_event TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS provider                 ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS model                    ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS billing                  ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS billing_class            ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS billing_fallback         ON gateway_route_event TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS switched                 ON gateway_route_event TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS switch_kind              ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS previous_provider        ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS previous_model           ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS previous_billing_class   ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS score                    ON gateway_route_event TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS latency_ms               ON gateway_route_event TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS status                   ON gateway_route_event TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS upstream_error           ON gateway_route_event TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS breakdown_json           ON gateway_route_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS rejected_json            ON gateway_route_event TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS gateway_route_event_created_at ON gateway_route_event FIELDS created_at;
