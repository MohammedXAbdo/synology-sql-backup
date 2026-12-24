package sqlengine

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ChainRecord is the minimal backup record metadata needed for PITR chain resolution and retention.
type ChainRecord struct {
	ID                string    `json:"id"`
	DatabaseName      string    `json:"database_name"`
	BackupType        string    `json:"backup_type"` // FULL, DIFF, LOG
	ChainID           string    `json:"chain_id"`    // ID of base FULL record
	FirstLSN          string    `json:"first_lsn"`
	LastLSN           string    `json:"last_lsn"`
	DatabaseBackupLSN string    `json:"database_backup_lsn"`
	CompletedAt       time.Time `json:"completed_at"`
	CopyOnly          bool      `json:"copy_only"`
	Status            string    `json:"status"`
	Pinned            bool      `json:"pinned"`
	Verified          bool      `json:"verified"`
}

// RetentionPolicy configures chain-based or GFS (Grandfather-Father-Son) pruning.
type RetentionPolicy struct {
	Mode    string // "chains" or "gfs"
	Chains  int
	Daily   int
	Weekly  int
	Monthly int
}

// ResolveRestoreChain resolves the exact ordered recovery sequence (FULL -> optional DIFF -> ordered LOGs)
// for either a specific targetRecordID OR a Point-in-Time stopAt timestamp.
func ResolveRestoreChain(records []ChainRecord, targetRecordID string, stopAt *time.Time) ([]ChainRecord, error) {
	completed := make([]ChainRecord, 0, len(records))
	byID := make(map[string]ChainRecord, len(records))
	for _, r := range records {
		if strings.ToLower(r.Status) != "completed" {
			continue
		}
		completed = append(completed, r)
		byID[r.ID] = r
	}
	if len(completed) == 0 {
		return nil, errors.New("no completed backup records available for this database")
	}

	sort.Slice(completed, func(i, j int) bool {
		if completed[i].CompletedAt.Equal(completed[j].CompletedAt) {
			return completed[i].ID < completed[j].ID
		}
		return completed[i].CompletedAt.Before(completed[j].CompletedAt)
	})

	// Case 1: Point-in-Time Recovery (STOPAT timestamp)
	if stopAt != nil && targetRecordID == "" {
		ts := stopAt.UTC()
		// Find latest non-copy-only FULL completed at or before ts
		var baseFull *ChainRecord
		for i := len(completed) - 1; i >= 0; i-- {
			r := completed[i]
			if r.BackupType == "FULL" && !r.CopyOnly && !r.CompletedAt.UTC().After(ts) {
				cp := r
				baseFull = &cp
				break
			}
		}
		if baseFull == nil {
			// Fallback to copy-only FULL if no regular FULL precedes ts
			for i := len(completed) - 1; i >= 0; i-- {
				r := completed[i]
				if r.BackupType == "FULL" && !r.CompletedAt.UTC().After(ts) {
					cp := r
					baseFull = &cp
					break
				}
			}
		}
		if baseFull == nil {
			return nil, fmt.Errorf("no FULL backup found before %s", ts.Format(time.RFC3339))
		}
		if baseFull.CopyOnly {
			return []ChainRecord{*baseFull}, nil
		}

		chain := []ChainRecord{*baseFull}
		chainID := baseFull.ChainID
		if chainID == "" {
			chainID = baseFull.ID
		}

		// Latest DIFF belonging to this chain completed at or before ts
		var latestDiff *ChainRecord
		for i := range completed {
			r := completed[i]
			if r.ChainID == chainID && r.BackupType == "DIFF" && !r.CompletedAt.UTC().After(ts) {
				cp := r
				latestDiff = &cp
			}
		}
		afterTime := baseFull.CompletedAt.UTC()
		if latestDiff != nil {
			chain = append(chain, *latestDiff)
			afterTime = latestDiff.CompletedAt.UTC()
		}

		// Collect ordered LOG backups after afterTime up to the first LOG covering >= ts.
		for _, r := range completed {
			if r.ChainID != chainID || r.BackupType != "LOG" {
				continue
			}
			rt := r.CompletedAt.UTC()
			if rt.Before(afterTime) || rt.Equal(afterTime) {
				continue
			}
			chain = append(chain, r)
			if !rt.Before(ts) {
				break
			}
		}
		return chain, nil
	}

	// Case 2: Specific target backup record
	target, ok := byID[targetRecordID]
	if !ok {
		return nil, fmt.Errorf("backup record %s not found or not completed", targetRecordID)
	}
	if target.BackupType == "FULL" {
		return []ChainRecord{target}, nil
	}

	chainID := target.ChainID
	if chainID == "" {
		return nil, fmt.Errorf("backup record %s is missing base chain_id", target.ID)
	}
	baseFull, ok := byID[chainID]
	if !ok || baseFull.BackupType != "FULL" {
		return nil, fmt.Errorf("broken chain: base FULL backup %s is missing", chainID)
	}

	if target.BackupType == "DIFF" {
		return []ChainRecord{baseFull, target}, nil
	}

	// Target is a LOG backup: FULL -> optional latest DIFF before target -> ordered LOGs up to target.
	chain := []ChainRecord{baseFull}
	var latestDiff *ChainRecord
	for i := range completed {
		r := completed[i]
		if r.ChainID == chainID && r.BackupType == "DIFF" && !r.CompletedAt.After(target.CompletedAt) {
			cp := r
			latestDiff = &cp
		}
	}
	afterTime := baseFull.CompletedAt
	if latestDiff != nil {
		chain = append(chain, *latestDiff)
		afterTime = latestDiff.CompletedAt
	}

	for _, r := range completed {
		if r.ChainID != chainID || r.BackupType != "LOG" {
			continue
		}
		if r.CompletedAt.Before(afterTime) || r.CompletedAt.Equal(afterTime) {
			continue
		}
		if r.CompletedAt.After(target.CompletedAt) {
			break
		}
		chain = append(chain, r)
		if r.ID == target.ID {
			break
		}
	}
	if chain[len(chain)-1].ID != target.ID {
		return nil, fmt.Errorf("unable to link target LOG backup %s into chain %s", target.ID, chainID)
	}
	return chain, nil
}

// ComputeExpiredChains returns chain_ids that can safely be pruned under the given policy.
// It never deletes pinned chains and always retains at least the latest completed chain.
func ComputeExpiredChains(records []ChainRecord, policy RetentionPolicy, now time.Time) []string {
	type chainSummary struct {
		id         string
		completed  time.Time
		pinned     bool
		hasFull    bool
		isCopyOnly bool
	}

	chainsMap := make(map[string]*chainSummary)
	for _, r := range records {
		if strings.ToLower(r.Status) != "completed" {
			continue
		}
		cid := r.ChainID
		if cid == "" {
			cid = r.ID
		}
		cs, ok := chainsMap[cid]
		if !ok {
			cs = &chainSummary{id: cid}
			chainsMap[cid] = cs
		}
		if r.Pinned {
			cs.pinned = true
		}
		if r.BackupType == "FULL" {
			cs.hasFull = true
			cs.isCopyOnly = r.CopyOnly
			cs.completed = r.CompletedAt.UTC()
		} else if cs.completed.IsZero() && r.CompletedAt.UTC().After(cs.completed) {
			cs.completed = r.CompletedAt.UTC()
		}
	}

	var list []*chainSummary
	for _, cs := range chainsMap {
		if cs.hasFull {
			list = append(list, cs)
		}
	}
	if len(list) <= 1 {
		return nil
	}

	// Sort newest first.
	sort.Slice(list, func(i, j int) bool {
		if list[i].completed.Equal(list[j].completed) {
			return list[i].id > list[j].id
		}
		return list[i].completed.After(list[j].completed)
	})

	keep := make(map[string]bool)
	// Always protect newest chain and any pinned chain.
	keep[list[0].id] = true
	for _, cs := range list {
		if cs.pinned {
			keep[cs.id] = true
		}
	}

	mode := strings.ToLower(strings.TrimSpace(policy.Mode))
	if mode == "gfs" {
		dailyLimit := policy.Daily
		if dailyLimit <= 0 {
			dailyLimit = 7
		}
		weeklyLimit := policy.Weekly
		if weeklyLimit <= 0 {
			weeklyLimit = 4
		}
		monthlyLimit := policy.Monthly
		if monthlyLimit <= 0 {
			monthlyLimit = 3
		}

		daysSeen := make(map[string]bool)
		weeksSeen := make(map[string]bool)
		monthsSeen := make(map[string]bool)

		for _, cs := range list {
			dayKey := cs.completed.Format("2006-01-02")
			yr, wk := cs.completed.ISOWeek()
			weekKey := fmt.Sprintf("%04d-W%02d", yr, wk)
			monthKey := cs.completed.Format("2006-01")

			if !daysSeen[dayKey] && len(daysSeen) < dailyLimit {
				daysSeen[dayKey] = true
				keep[cs.id] = true
			}
			if !weeksSeen[weekKey] && len(weeksSeen) < weeklyLimit {
				weeksSeen[weekKey] = true
				keep[cs.id] = true
			}
			if !monthsSeen[monthKey] && len(monthsSeen) < monthlyLimit {
				monthsSeen[monthKey] = true
				keep[cs.id] = true
			}
		}
	} else {
		maxChains := policy.Chains
		if maxChains <= 0 {
			maxChains = 7
		}
		keptCount := 0
		for _, cs := range list {
			if keptCount < maxChains {
				keep[cs.id] = true
				keptCount++
			}
		}
	}

	_ = now
	var expired []string
	for _, cs := range list {
		if !keep[cs.id] {
			expired = append(expired, cs.id)
		}
	}
	return expired
}
