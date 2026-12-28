package native

import (
	"errors"
	"path/filepath"
)

// Model files can be held by an adapter, a loaded base, an embedding worker
// or a media command. The caller holds the training lock through deletion.
func (s *Service) removeModelFiles(paths []string, repo string, remove func() error) error {
	t := &s.training
	if t.busy() {
		return errors.New("训练或导出期间不能删除模型文件")
	}
	select {
	case s.embedding.gate <- struct{}{}:
		// File retirement owns the pipe mutex only. No inference lease was acquired.
		defer func() { <-s.embedding.gate }()
	default:
		return errors.New("请等待嵌入模型完成当前操作")
	}
	embedding := str(obj(s.get(embeddingSetting, nil)), "path")
	base := ""
	if filepath.IsAbs(embedding) {
		base = str(configAt(join(embedding, "adapter_config.json")), "base_model_name_or_path")
	}
	canonical := func(path string) string {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			return resolved
		}
		return filepath.Clean(path)
	}
	// Model libraries may return a canonical name (for example /private/var
	// on macOS) even when the user selected the same path through a symlink.
	targets := make(map[string]bool, len(paths))
	for _, p := range paths {
		targets[filepath.Clean(p)] = true
		targets[canonical(p)] = true
	}
	belongs := func(file string) bool {
		for {
			if targets[file] {
				return true
			}
			parent := filepath.Dir(file)
			if parent == file {
				return false
			}
			file = parent
		}
	}
	uses := func(path string) bool {
		return filepath.IsAbs(path) && (belongs(filepath.Clean(path)) || belongs(canonical(path)))
	}
	if uses(embedding) || uses(base) {
		return errors.New("此目录供嵌入模型使用，请先更换模型或恢复内置检索")
	}
	s.media.mu.Lock()
	defer s.media.mu.Unlock()
	if len(s.media.running) > 0 {
		return errors.New("请等待媒体任务结束")
	}
	for _, model := range s.media.models {
		if uses(model.path) {
			return errors.New("请先卸载使用此目录的媒体模型")
		}
		for _, arg := range model.args {
			if uses(arg) {
				return errors.New("请先卸载使用此目录的媒体模型")
			}
		}
		for _, a := range model.loras {
			if uses(str(obj(a), "path")) || uses(str(obj(a), "id")) {
				return errors.New("请先卸载使用此适配器的媒体模型")
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if uses(s.helperPath) {
		return errors.New("请等待辅助模型完成当前任务")
	}
	if s.loading != nil {
		return errors.New("请等待模型加载完成")
	}
	for _, d := range s.jobs {
		if repo != "" && d.working() && d.repo == repo {
			return errors.New("模型正在下载")
		}
	}
	for _, srv := range s.models {
		if uses(srv.file) || uses(srv.proj) || uses(srv.ple) {
			return errors.New("请先卸载正在使用此目录的模型")
		}
		for _, file := range srv.dependencies {
			if uses(file) {
				return errors.New("请先卸载正在使用此基座或配套文件的模型")
			}
		}
	}
	if remove == nil {
		return nil
	}
	if err := remove(); err != nil {
		return err
	}
	if uses(t.checkpoint) {
		t.checkpoint, t.loadID, t.loadOptions = "", "", nil
	}
	return nil
}
