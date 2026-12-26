USE NS silphium DB main;

-- SDLC control plane tables.
-- All definitions are additive and idempotent: startup applies this file on
-- every boot through store.ApplySchema.

DEFINE TABLE IF NOT EXISTS project SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON project TYPE string;
DEFINE FIELD IF NOT EXISTS name ON project TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS path ON project TYPE option<string>;
DEFINE FIELD IF NOT EXISTS created_at ON project TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON project TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS project_key ON project FIELDS key UNIQUE;

DEFINE TABLE IF NOT EXISTS bot SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON bot TYPE string;
DEFINE FIELD IF NOT EXISTS name ON bot TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS role ON bot TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON bot TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS system_prompt ON bot TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS driver_profile_key ON bot TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS allowed_tools ON bot TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS enabled ON bot TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS created_at ON bot TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON bot TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS bot_key ON bot FIELDS key UNIQUE;

DEFINE TABLE IF NOT EXISTS agent_driver_profile SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON agent_driver_profile TYPE string;
DEFINE FIELD IF NOT EXISTS name ON agent_driver_profile TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS driver ON agent_driver_profile TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS model ON agent_driver_profile TYPE option<string>;
DEFINE FIELD IF NOT EXISTS permission_mode ON agent_driver_profile TYPE option<string>;
DEFINE FIELD IF NOT EXISTS timeout_seconds ON agent_driver_profile TYPE int DEFAULT 1800;
DEFINE FIELD IF NOT EXISTS created_at ON agent_driver_profile TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON agent_driver_profile TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS agent_driver_profile_key ON agent_driver_profile FIELDS key UNIQUE;

DEFINE TABLE IF NOT EXISTS workflow_template SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON workflow_template TYPE string;
DEFINE FIELD IF NOT EXISTS name ON workflow_template TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON workflow_template TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS type ON workflow_template TYPE string DEFAULT 'feature';
DEFINE FIELD IF NOT EXISTS version ON workflow_template TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS workflow ON workflow_template TYPE object FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON workflow_template TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON workflow_template TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS workflow_template_key ON workflow_template FIELDS key UNIQUE;

DEFINE TABLE IF NOT EXISTS work_item SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS project ON work_item TYPE option<record<project>>;
DEFINE FIELD IF NOT EXISTS title ON work_item TYPE string;
DEFINE FIELD IF NOT EXISTS description ON work_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS type ON work_item TYPE string DEFAULT 'feature';
DEFINE FIELD IF NOT EXISTS workflow_key ON work_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS workspace ON work_item TYPE option<string>;
DEFINE FIELD IF NOT EXISTS status ON work_item TYPE string DEFAULT 'open';
DEFINE FIELD IF NOT EXISTS current_stage ON work_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS intent ON work_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS intent_confidence ON work_item TYPE float DEFAULT 0.0;
DEFINE FIELD IF NOT EXISTS summary ON work_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS error ON work_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON work_item TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON work_item TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS completed_at ON work_item TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS work_item_created_at ON work_item FIELDS created_at;
DEFINE INDEX IF NOT EXISTS work_item_status ON work_item FIELDS status;

DEFINE TABLE IF NOT EXISTS stage_run SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS work_item ON stage_run TYPE record<work_item>;
DEFINE FIELD IF NOT EXISTS stage ON stage_run TYPE string;
DEFINE FIELD IF NOT EXISTS attempt ON stage_run TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS role ON stage_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS status ON stage_run TYPE string DEFAULT 'pending';
DEFINE FIELD IF NOT EXISTS outcome ON stage_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS summary ON stage_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS output ON stage_run TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS error ON stage_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON stage_run TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS started_at ON stage_run TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS completed_at ON stage_run TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS stage_run_work_item ON stage_run FIELDS work_item, created_at;
DEFINE INDEX IF NOT EXISTS stage_run_attempt ON stage_run FIELDS work_item, stage, attempt UNIQUE;

DEFINE TABLE IF NOT EXISTS task SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS work_item ON task TYPE record<work_item>;
DEFINE FIELD IF NOT EXISTS stage_run ON task TYPE record<stage_run>;
DEFINE FIELD IF NOT EXISTS title ON task TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS role ON task TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS status ON task TYPE string DEFAULT 'pending';
DEFINE FIELD IF NOT EXISTS summary ON task TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON task TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON task TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS task_work_item ON task FIELDS work_item, created_at;
DEFINE INDEX IF NOT EXISTS task_stage_run ON task FIELDS stage_run;

DEFINE TABLE IF NOT EXISTS gate SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS work_item ON gate TYPE record<work_item>;
DEFINE FIELD IF NOT EXISTS stage_run ON gate TYPE record<stage_run>;
DEFINE FIELD IF NOT EXISTS stage ON gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS kind ON gate TYPE string DEFAULT 'human';
DEFINE FIELD IF NOT EXISTS status ON gate TYPE string DEFAULT 'pending';
DEFINE FIELD IF NOT EXISTS title ON gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS decision_note ON gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS decided_by ON gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON gate TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS decided_at ON gate TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS gate_work_item ON gate FIELDS work_item, created_at;
DEFINE INDEX IF NOT EXISTS gate_status ON gate FIELDS status;

DEFINE TABLE IF NOT EXISTS artifact SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS work_item ON artifact TYPE record<work_item>;
DEFINE FIELD IF NOT EXISTS stage_run ON artifact TYPE record<stage_run>;
DEFINE FIELD IF NOT EXISTS kind ON artifact TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS name ON artifact TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS content ON artifact TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS data ON artifact TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON artifact TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS artifact_work_item ON artifact FIELDS work_item, created_at;
DEFINE INDEX IF NOT EXISTS artifact_stage_run ON artifact FIELDS stage_run;

DEFINE TABLE IF NOT EXISTS dispatch SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS work_item ON dispatch TYPE record<work_item>;
DEFINE FIELD IF NOT EXISTS stage_run ON dispatch TYPE record<stage_run>;
DEFINE FIELD IF NOT EXISTS task ON dispatch TYPE option<record<task>>;
DEFINE FIELD IF NOT EXISTS bot ON dispatch TYPE option<record<bot>>;
DEFINE FIELD IF NOT EXISTS bot_key ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS bot_role ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS driver_key ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS workflow_key ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS stage ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS status ON dispatch TYPE string DEFAULT 'running';
DEFINE FIELD IF NOT EXISTS session_id ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS model ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS permission_mode ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS cwd ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS prompt_version ON dispatch TYPE option<record<prompt_version>>;
DEFINE FIELD IF NOT EXISTS prompt_hash ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS prompt_text ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS error ON dispatch TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS usage ON dispatch TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON dispatch TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS started_at ON dispatch TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS completed_at ON dispatch TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS dispatch_work_item ON dispatch FIELDS work_item, created_at;
DEFINE INDEX IF NOT EXISTS dispatch_stage_run ON dispatch FIELDS stage_run;
DEFINE INDEX IF NOT EXISTS dispatch_status ON dispatch FIELDS status;

DEFINE TABLE IF NOT EXISTS dispatch_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS dispatch ON dispatch_event TYPE record<dispatch>;
DEFINE FIELD IF NOT EXISTS work_item ON dispatch_event TYPE record<work_item>;
DEFINE FIELD IF NOT EXISTS seq ON dispatch_event TYPE int;
DEFINE FIELD IF NOT EXISTS type ON dispatch_event TYPE string;
DEFINE FIELD IF NOT EXISTS payload ON dispatch_event TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON dispatch_event TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS dispatch_event_dispatch_seq ON dispatch_event FIELDS dispatch, seq UNIQUE;
DEFINE INDEX IF NOT EXISTS dispatch_event_work_item ON dispatch_event FIELDS work_item, created_at;

DEFINE TABLE IF NOT EXISTS inbox_message SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS work_item ON inbox_message TYPE record<work_item>;
DEFINE FIELD IF NOT EXISTS sender ON inbox_message TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS recipient ON inbox_message TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS kind ON inbox_message TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS content ON inbox_message TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS data ON inbox_message TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON inbox_message TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS inbox_message_work_item ON inbox_message FIELDS work_item, created_at;

DEFINE TABLE IF NOT EXISTS prompt_template SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON prompt_template TYPE string;
DEFINE FIELD IF NOT EXISTS name ON prompt_template TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON prompt_template TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON prompt_template TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON prompt_template TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS prompt_template_key ON prompt_template FIELDS key UNIQUE;

DEFINE TABLE IF NOT EXISTS prompt_version SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS template ON prompt_version TYPE record<prompt_template>;
DEFINE FIELD IF NOT EXISTS template_key ON prompt_version TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS version ON prompt_version TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS hash ON prompt_version TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS text ON prompt_version TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS layers ON prompt_version TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON prompt_version TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS prompt_version_version ON prompt_version FIELDS template, version UNIQUE;
DEFINE INDEX IF NOT EXISTS prompt_version_hash ON prompt_version FIELDS template, hash UNIQUE;
