package native

import (
	"encoding/hex"
	"errors"
	"os"
)

func recipeDirMatches(parent *os.Root, name, identity string) bool {
	if identity == "" {
		return false
	}
	dir, err := openWorkspaceDir(parent, name)
	if err != nil {
		return false
	}
	defer dir.Close()
	actual, err := rootIdentity(dir)
	return err == nil && actual == identity
}

func (s *Service) forgetRecipeOutput(id string) {
	if _, err := s.db.Exec("DELETE FROM bq_recipe_staging WHERE id=?", id); err != nil {
		s.log("未能清除配方临时目录记录，将在下次启动时重试")
	}
}

// Only the native writer can create a staging entry. Neither imported history
// nor paths in recipe JSON are authority to remove a directory. Recover the
// narrow interval between publishing files and committing the final summary.
func (s *Service) recoverRecipeOutputs() error {
	entries, err := rows(s.db, "SELECT s.id,s.identity,e.record_json FROM bq_recipe_staging s LEFT JOIN data_recipe_executions e ON e.id=s.id")
	if err != nil || len(entries) == 0 {
		return err
	}
	dir, err := s.datasetDir("recipes", false)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log("配方产物目录不可用，跳过恢复")
		}
		return nil
	}
	defer dir.Close()
	for _, entry := range entries {
		id, identity := str(entry, "id"), str(entry, "identity")
		if _, e := hex.DecodeString(id); len(id) != 32 || e != nil {
			continue
		}
		tmp, final := ".pending-"+id, "recipe_bq_"+id
		switch {
		case recipeDirMatches(dir, tmp, identity):
			if err := dir.RemoveAll(tmp); err != nil {
				s.log("无法清理中断的配方临时文件，下次启动时重试")
				continue
			}
		case recipeDirMatches(dir, final, identity):
			record := obj(entry["record"])
			if record["bqNative"] == true && str(record, "id") == id && !recipeTerminal(str(record, "status")) {
				path, meta, err := s.recipeArtifact(id, "", "")
				if err != nil || num(meta, "num_records") <= 0 || num(meta, "created_at") != num(record, "createdAt") {
					continue
				}
				count, target := num(meta, "num_records"), num(meta, "target_num_records")
				record["status"], record["stage"] = "completed", "已恢复生成的数据集"
				record["artifact_path"], record["artifactPath"] = path, path
				record["analysis"], record["has_analysis"] = meta, true
				record["dataset_rows"], record["cols"] = count, len(list(meta["columns"]))
				record["progress"] = M{"done": target, "total": target, "failed": max(0, target-count), "percent": 100}
				record["finished_at"] = float64(now()) / 1000
				if st, e := dir.Stat(final); e == nil {
					record["finished_at"] = float64(st.ModTime().UnixMilli()) / 1000
				}
				delete(record, "approvals")
				delete(record, "error")
				if err := s.saveJob(record); err != nil {
					continue
				}
			}
		}
		s.forgetRecipeOutput(id)
	}
	return nil
}
