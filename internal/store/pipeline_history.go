package store

import "strings"

// MySQL commits column additions independently of migration bookkeeping.
// A restart after an addition must still finish 0068.
func (s *Store) pipelineHistoryAlterApplied(stmt string) (bool, error) {
	var table string
	switch stmt = strings.TrimSpace(stmt); stmt {
	case "ALTER TABLE pipeline_configs ADD COLUMN history_version_id VARCHAR(64) NULL":
		table = "pipeline_configs"
	case "ALTER TABLE pipeline_runs ADD COLUMN history_version_id VARCHAR(64) NULL":
		table = "pipeline_runs"
	default:
		return false, nil
	}
	var count int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM information_schema.COLUMNS
	  WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? AND COLUMN_NAME='history_version_id'`, table).Scan(&count)
	return count > 0, err
}
