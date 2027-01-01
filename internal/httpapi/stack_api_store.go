package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/huangchengsir/pipewright/internal/tenantdb"
	"strings"
	"sync"
	"time"
)

var errStackAPIOnlyStoppedRemovable = errors.New("stack-api: only stopped cached services can be force deleted")

// stackAPICache persists Stack-API first-tab service/task snapshots and each
// registered server's swarm node inventory.
type stackAPICache struct {
	db *sql.DB
	mu sync.Mutex
}

func newStackAPICache(db *sql.DB) *stackAPICache {
	if db == nil {
		return nil
	}
	return &stackAPICache{db: db}
}

func (c *stackAPICache) loadServices(ctx context.Context, serverID string) (serverStackServicesDTO, bool, error) {
	if c == nil {
		return serverStackServicesDTO{}, false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loadServicesLocked(ctx, serverID)
}

func (c *stackAPICache) loadServicesLocked(ctx context.Context, serverID string) (serverStackServicesDTO, bool, error) {
	out := serverStackServicesDTO{}
	if c == nil || c.db == nil {
		return out, false, nil
	}
	var payload string
	err := c.conn(ctx).QueryRowContext(ctx,
		`SELECT payload_json FROM stack_api_services WHERE server_id=?`, serverID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	if err := json.Unmarshal([]byte(payload), &out); err != nil {
		return serverStackServicesDTO{}, false, nil
	}
	if out.Services == nil {
		out.Services = []dockerServiceDTO{}
	}
	return out, true, nil
}

func (c *stackAPICache) saveServices(ctx context.Context, serverID, serverIP string, payload serverStackServicesDTO) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saveServicesLocked(ctx, serverID, serverIP, payload)
}

func (c *stackAPICache) saveServicesLocked(ctx context.Context, serverID, serverIP string, payload serverStackServicesDTO) error {
	if c == nil || c.db == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	tx, err := c.conn(ctx).BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM stack_api_services WHERE server_id=?`, serverID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO stack_api_services (server_id, server_ip, payload_json, collected_at) VALUES (?,?,?,?)`,
		serverID, serverIP, string(raw), payload.CollectedAt); err != nil {
		return err
	}
	return tx.Commit()
}

// deleteServicesForServer removes only the first-tab service cache (used when a
// node label action changes runtime state and a poll/refresh repopulates it).
func (c *stackAPICache) deleteServicesForServer(ctx context.Context, serverID string) error {
	if c == nil || c.db == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.conn(ctx).ExecContext(ctx, `DELETE FROM stack_api_services WHERE server_id=?`, serverID)
	return err
}

func (c *stackAPICache) loadNodes(ctx context.Context, serverID string) ([]stackAPINodeDTO, string, error) {
	nodes := []stackAPINodeDTO{}
	if c == nil || c.db == nil {
		return nodes, "", nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rows, err := c.conn(ctx).QueryContext(ctx,
		`SELECT server_ip, node_id, node_ip, hostname, labels_json, status, availability, manager_status, engine_version, collected_at
		 FROM stack_api_nodes WHERE server_id=? ORDER BY hostname, node_id`, serverID)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()
	collectedAt := ""
	for rows.Next() {
		var item stackAPINodeDTO
		var labelsJSON string
		if err := rows.Scan(&item.ServerIP, &item.NodeID, &item.NodeIP, &item.Hostname, &labelsJSON,
			&item.Status, &item.Availability, &item.ManagerStatus, &item.EngineVersion, &collectedAt); err != nil {
			return nil, "", err
		}
		labels := map[string]string{}
		if labelsJSON != "" {
			_ = json.Unmarshal([]byte(labelsJSON), &labels)
		}
		item.Labels = labels
		nodes = append(nodes, item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	return nodes, collectedAt, nil
}

func (c *stackAPICache) replaceNodes(ctx context.Context, serverID, serverIP string, nodes []stackAPINodeDTO, collectedAt string) error {
	if c == nil || c.db == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	tx, err := c.conn(ctx).BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM stack_api_nodes WHERE server_id=?`, serverID); err != nil {
		return err
	}
	for _, node := range nodes {
		labels := node.Labels
		if labels == nil {
			labels = map[string]string{}
		}
		rawLabels, err := json.Marshal(labels)
		if err != nil {
			return err
		}
		ip := node.ServerIP
		if ip == "" {
			ip = serverIP
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO stack_api_nodes
			 (server_id, server_ip, node_id, node_ip, hostname, labels_json, status, availability, manager_status, engine_version, collected_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			serverID, ip, node.NodeID, node.NodeIP, node.Hostname, string(rawLabels),
			node.Status, node.Availability, node.ManagerStatus, node.EngineVersion, collectedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// normalizeStoppedTaskName 去掉历史任务行的 `\_ ` 前缀,保证历史/当前行命名一致。
func normalizeStoppedTaskName(name string) string {
	name = strings.TrimSpace(name)
	return strings.TrimSpace(strings.TrimPrefix(name, `\_ `))
}

// setStoppedTaskNode records task NAME -> stopped NODE relation in the server's
// cached service payload; node="" removes the relation.
func (c *stackAPICache) setStoppedTaskNode(ctx context.Context, serverID, serverIP, taskName, node string) error {
	taskName = normalizeStoppedTaskName(taskName)
	if c == nil || c.db == nil || taskName == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	payload, ok, err := c.loadServicesLocked(ctx, serverID)
	if err != nil {
		return err
	}
	if !ok {
		payload = serverStackServicesDTO{
			ServerID:    serverID,
			Services:    []dockerServiceDTO{},
			CollectedAt: time.Now().UTC().Format(time.RFC3339),
		}
	}
	if node == "" {
		if payload.StoppedTaskNodes != nil {
			delete(payload.StoppedTaskNodes, taskName)
			if len(payload.StoppedTaskNodes) == 0 {
				payload.StoppedTaskNodes = nil
			}
		}
	} else {
		if payload.StoppedTaskNodes == nil {
			payload.StoppedTaskNodes = map[string]string{}
		}
		payload.StoppedTaskNodes[taskName] = node
	}
	return c.saveServicesLocked(ctx, serverID, serverIP, payload)
}

func (c *stackAPICache) lookupStoppedTaskNode(ctx context.Context, serverID, taskName string) (string, bool, error) {
	if c == nil || c.db == nil || taskName == "" {
		return "", false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	payload, ok, err := c.loadServicesLocked(ctx, serverID)
	if err != nil || !ok {
		return "", false, err
	}
	node := payload.StoppedTaskNodes[taskName]
	if node == "" {
		node = payload.StoppedTaskNodes[normalizeStoppedTaskName(taskName)]
	}
	return node, node != "", nil
}

// removeStoppedServices removes stopped cached service entries for a stack (or
// one stopped service by name) and persists the updated cache payload.
func (c *stackAPICache) removeStoppedServices(ctx context.Context, serverID, serverIP, stackName, serviceName string) (int, serverStackServicesDTO, bool, error) {
	if c == nil || c.db == nil {
		return 0, serverStackServicesDTO{}, false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cached, ok, err := c.loadServicesLocked(ctx, serverID)
	if err != nil || !ok {
		return 0, cached, ok, err
	}
	kept := make([]dockerServiceDTO, 0, len(cached.Services))
	deleted := 0
	for _, svc := range cached.Services {
		match := false
		if serviceName != "" {
			match = svc.Name == serviceName
		} else if stackName != "" {
			match = stackAPIMatchServiceDTO(svc, stackName)
		}
		if !match {
			kept = append(kept, svc)
			continue
		}
		if !svc.Stopped {
			if serviceName != "" {
				return 0, cached, true, errStackAPIOnlyStoppedRemovable
			}
			kept = append(kept, svc)
			continue
		}
		deleted++
	}
	if deleted == 0 {
		return 0, cached, true, nil
	}
	cached.Services = kept
	if err := c.saveServicesLocked(ctx, serverID, serverIP, cached); err != nil {
		return 0, cached, true, err
	}
	return deleted, cached, true, nil
}

func (c *stackAPICache) deleteServer(ctx context.Context, serverID string) error {
	if c == nil || c.db == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	tx, err := c.conn(ctx).BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM stack_api_services WHERE server_id=?`, serverID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM stack_api_nodes WHERE server_id=?`, serverID); err != nil {
		return err
	}
	return tx.Commit()
}

// conn resolves the caller's per-tenant database for the current request,
// falling back to the master connection when ctx carries no tenant store
// (background jobs and legacy single-administrator sessions).
func (c *stackAPICache) conn(ctx context.Context) *sql.DB {
	return tenantdb.Select(ctx, c.db)
}
