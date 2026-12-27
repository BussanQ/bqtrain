package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"bqtrain/internal/hostenv"
)

// The operator selects a trusted AMD converter. Never execute a script
// from the model, its repository, an export request or the current directory.
func q4nxConverter() string {
	dir := os.Getenv("BQTRAIN_Q4NX_CONVERTER_DIR")
	if !filepath.IsAbs(dir) || !nonemptyWeight(join(dir, "convert.py")) ||
		!nonemptyWeight(join(dir, "q4nx", "__init__.py")) {
		return ""
	}
	return filepath.Clean(dir)
}

func (s *Service) q4nxPython() string {
	if path := os.Getenv("BQTRAIN_Q4NX_PYTHON"); path != "" {
		if st, e := os.Stat(path); filepath.IsAbs(path) && e == nil && st.Mode().IsRegular() {
			return path
		}
		return ""
	}
	return hostenv.Interpreter(s.root, s.cfg)
}

func (s *Service) validateQ4NX(m M) error {
	if q4nxConverter() == "" || s.q4nxPython() == "" {
		return errors.New("请配置 AMD FastFlowLM 转换器目录和 Python 解释器")
	}
	base := str(m, "base_model")
	if !filepath.IsAbs(base) && !validRepo(base) {
		return errors.New("请指定基础模型目录或 Hub ID")
	}
	if input := str(m, "gguf_path"); input != "" {
		if !filepath.IsAbs(input) || !gguf(input) || str(m, "repo_id") != "" || str(m, "filename") != "" {
			return errors.New("请指定一个本机 GGUF 文件")
		}
	} else if name := str(m, "filename"); !validRepo(str(m, "repo_id")) || !gguf(name) || !safeFile(name) || shards.MatchString(name) {
		return errors.New("请指定 GGUF 仓库和单个文件名")
	}
	if m["push_to_hub"] == true {
		return errors.New("Q4NX 仅保存到本机")
	}
	return nil
}

func q4nxType(header M) bool {
	switch num(header, "file_type") {
	case 2, 3, 15: // llama.cpp Q4_0, Q4_1, Q4_K_M
		return true
	}
	return false
}

var q4nxAssets = []string{
	"config.json",
	"generation_config.json",
	"tokenizer.json",
	"tokenizer_config.json",
	"tokenizer.model",
	"special_tokens_map.json",
	"chat_template.jinja",
	"vocab.json",
	"merges.txt",
	"added_tokens.json",
}

// Resolve Hub inputs in Go. Pin downloads to a revision and verify every
// file before handing any bytes to the converter. No token reaches the CLI.
func (s *Service) q4nxDownload(ctx context.Context, repo, token, dest string, names []string) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", "/", nil)
	req.Header.Set("X-HF-Token", token)
	origin, err := s.modelOrigin(req, repo, "huggingface")
	if err != nil {
		return err
	}
	index, err := origin.manifest(ctx)
	if err != nil {
		return err
	}
	if !revision.MatchString(index.SHA) {
		return errors.New("模型仓库缺少有效的版本号")
	}
	var selected []file
	for _, f := range index.Siblings {
		if slices.Contains(names, f.Name) {
			selected = append(selected, f)
		}
	}
	files, err := verifyManifestFiles(selected, false)
	if err != nil {
		return err
	}
	for _, f := range files {
		if !gguf(f.Name) && f.Size > 128<<20 {
			return errors.New("模型配置或分词器文件过大")
		}
		if err := downloadConversionFile(ctx, origin, index.SHA, f, dest); err != nil {
			return err
		}
	}
	return nil
}

func downloadConversionFile(ctx context.Context, origin modelOrigin, rev string, f file, dest string) error {
	response, err := origin.open(ctx, rev, f.Name, 0)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return transportStatus("读取模型文件失败", response.StatusCode)
	}
	out, err := os.OpenFile(join(dest, filepath.Base(f.Name)), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if n, e := io.Copy(out, io.LimitReader(response.Body, f.Size+1)); e != nil || n != f.Size {
		return errors.New("转换文件下载不完整")
	}
	return verify(ctx, out, f)
}

func (s *Service) convertQ4NX(ctx context.Context, item M, dest string, started func(int)) error {
	if e := s.validateQ4NX(item); e != nil {
		return e
	}
	temp, e := os.MkdirTemp(filepath.Dir(dest), ".q4nx-inputs-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	token, source, base := str(item, "hf_token"), str(item, "gguf_path"), str(item, "base_model")
	if source == "" {
		name := str(item, "filename")
		if e = s.q4nxDownload(ctx, str(item, "repo_id"), token, temp, []string{name}); e != nil {
			return e
		}
		source = join(temp, filepath.Base(name))
	}
	if st, err := os.Stat(source); err != nil || !st.Mode().IsRegular() || shards.MatchString(source) {
		return errors.New("需要单个可读的 GGUF 文件")
	}
	header, e := readBaseGGUF(source)
	if e != nil {
		return e
	}
	if !q4nxType(header) {
		return errors.New("请选择 Q4_0、Q4_1 或 Q4_K_M 量化的 GGUF")
	}
	if !filepath.IsAbs(base) {
		if e = s.q4nxDownload(ctx, base, token, temp, q4nxAssets); e != nil {
			return e
		}
		base = temp
	}
	cfg := textConfig(configAt(join(base, "config.json")))
	if len(cfg) == 0 {
		return errors.New("未找到基础模型 config.json")
	}
	for key, attr := range map[string]string{"num_hidden_layers": "block_count", "hidden_size": "embedding_length"} {
		if n, want := num(header, attr), num(cfg, key); n > 0 && want > 0 && n != want {
			return errors.New("GGUF 与基础模型的层数或隐藏维度不匹配")
		}
	}
	// The converter uses its own relative configs/ folder. All other paths
	// are absolute, and only the staged model is kept after conversion.
	tool, py := q4nxConverter(), s.q4nxPython()
	if tool == "" || py == "" {
		return errors.New("转换器路径已变更")
	}
	out := join(temp, "compiled")
	if e = os.Mkdir(out, 0700); e != nil {
		return e
	}
	cmd := exec.CommandContext(ctx, py, "-EsBu", join(tool, "convert.py"), "-i", source, "-o", out, "-t", "language")
	cmd.Dir = tool
	cmd.Env = append(workerEnvironment(py, s.root, s.cache(), recipeHub), "HF_HUB_OFFLINE=1")
	prepareMCP(cmd)
	cmd.WaitDelay = 4 * time.Second
	if e = cmd.Start(); e != nil {
		return fmt.Errorf("启动 Q4NX 转换器失败：%w", e)
	}
	started(cmd.Process.Pid)
	if e = cmd.Wait(); e != nil {
		return fmt.Errorf("Q4NX 转换未完成，请检查转换器依赖和模型架构：%w", e)
	}
	model := join(out, "model.q4nx")
	if !nonemptyWeight(model) {
		return errors.New("转换器未生成 model.q4nx")
	}
	if e = os.Rename(model, join(dest, "model.q4nx")); e != nil {
		return e
	}
	for _, name := range q4nxAssets {
		src := join(base, name)
		if name == "tokenizer.json" && !nonemptyWeight(src) {
			src = join(out, name)
		}
		e = copyExportFile(ctx, src, dest)
		if e != nil && (!os.IsNotExist(e) || name == "config.json") {
			return e
		}
	}
	if !nonemptyWeight(join(dest, "tokenizer.json")) && !nonemptyWeight(join(dest, "tokenizer.model")) {
		return errors.New("未找到基础模型分词器")
	}
	return nil
}
