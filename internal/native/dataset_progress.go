package native

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
)

func datasetProgress(downloaded, total int64, complete bool) float64 {
	if complete {
		return 1
	}
	if total <= 0 {
		return 0
	}
	return min(0.99, float64(downloaded)/float64(total))
}

// After a restart, a previous download only counts as complete if the pinned
// revision, size and member count still match the verified download record.
// This path does not require network access or a running job.
func (s *Service) idleDatasetProgress(r *http.Request, repo string) (M, error) {
	ctx := r.Context()
	expected, _ := strconv.ParseInt(r.URL.Query().Get("expected_bytes"), 10, 64)
	expected = max(0, expected)
	var record struct {
		Repo     string `json:"repo_id"`
		State    string
		Revision string
		Count    int   `json:"file_count"`
		Total    int64 `json:"expected_bytes"`
	}
	var raw string
	key := downloadKey(repo, "", true)
	if s.db.QueryRowContext(ctx, "SELECT details FROM bq_dataset_download_history WHERE job=?", key).Scan(&raw) == nil &&
		json.Unmarshal([]byte(raw), &record) == nil && validRepo(record.Repo) && strings.EqualFold(record.Repo, repo) {
		repo = record.Repo
		if record.Total > 0 {
			expected = record.Total
		}
	}
	status := M{"state": "idle", "attempt": 1, "generation": 0, "expected_bytes": expected,
		"cache_measured": true, "complete_on_disk": false, "target_present": false}
	var complete bool
	var downloaded, completed int64
	for _, base := range s.datasetCaches() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		folder := datasetFolder(repo)
		dir, err := openDatasetCache(base, folder)
		if err != nil {
			if !os.IsNotExist(err) {
				status["cache_measured"] = false
			}
			continue
		}
		c := datasetCache{dir: dir, path: join(base, folder), snapshot: currentDatasetSnapshot(dir)}
		files, err := c.members(ctx)
		partial, _ := c.partialStats()
		dir.Close()
		if err != nil {
			status["cache_measured"] = false
			continue
		}
		final := planSize(files)
		recordMatches := record.State == "complete" && revision.MatchString(record.Revision) &&
			c.snapshot == join("snapshots", record.Revision) && len(files) == record.Count && record.Total == final
		if recordMatches {
			status["cache_path"] = c.path
			complete, downloaded, completed = true, final, final
			break
		}
		if final+partial > downloaded {
			status["cache_path"] = c.path
			downloaded, completed = final+partial, final
		}
	}
	status["downloaded_bytes"], status["completed_bytes"] = downloaded, completed
	status["complete_on_disk"], status["target_present"] = complete, downloaded > 0 || complete
	status["progress"] = datasetProgress(downloaded, expected, complete)
	return status, nil
}
