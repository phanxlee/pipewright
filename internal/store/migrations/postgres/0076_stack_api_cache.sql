-- Stack-API cache: first-tab service/task payload per registered server, and swarm nodes
-- collected at server registration / refreshed when the Node tab is active.
CREATE TABLE stack_api_services (
 server_id TEXT COLLATE "C" PRIMARY KEY,
 server_ip TEXT COLLATE "C" NOT NULL,
 payload_json TEXT NOT NULL,
 collected_at TEXT COLLATE "C" NOT NULL
);
CREATE TABLE stack_api_nodes (
 server_id TEXT COLLATE "C" NOT NULL,
 server_ip TEXT COLLATE "C" NOT NULL,
 node_id TEXT COLLATE "C" NOT NULL,
 node_ip TEXT COLLATE "C" NOT NULL DEFAULT '',
 hostname TEXT COLLATE "C" NOT NULL DEFAULT '',
 labels_json TEXT NOT NULL,
 status TEXT COLLATE "C" NOT NULL DEFAULT '',
 availability TEXT COLLATE "C" NOT NULL DEFAULT '',
 manager_status TEXT COLLATE "C" NOT NULL DEFAULT '',
 engine_version TEXT COLLATE "C" NOT NULL DEFAULT '',
 collected_at TEXT COLLATE "C" NOT NULL,
 PRIMARY KEY (server_id, node_id)
);
