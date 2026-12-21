-- Stack-API cache: first-tab service/task payload per registered server, and swarm nodes
-- collected at server registration / refreshed when the Node tab is active.
CREATE TABLE stack_api_services (
 server_id TEXT PRIMARY KEY,
 server_ip TEXT NOT NULL,
 payload_json TEXT NOT NULL,
 collected_at TEXT NOT NULL
);
CREATE TABLE stack_api_nodes (
 server_id TEXT NOT NULL,
 server_ip TEXT NOT NULL,
 node_id TEXT NOT NULL,
 node_ip TEXT NOT NULL DEFAULT '',
 hostname TEXT NOT NULL DEFAULT '',
 labels_json TEXT NOT NULL DEFAULT '{}',
 status TEXT NOT NULL DEFAULT '',
 availability TEXT NOT NULL DEFAULT '',
 manager_status TEXT NOT NULL DEFAULT '',
 engine_version TEXT NOT NULL DEFAULT '',
 collected_at TEXT NOT NULL,
 PRIMARY KEY (server_id, node_id)
);
