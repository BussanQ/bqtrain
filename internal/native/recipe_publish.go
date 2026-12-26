package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const recipeHub = "https://huggingface.co"
const lfsContent = "application/vnd.git-lfs+json"

var badPublish = errors.New("Hub 返回了无效的上传指令")

type recipePublisher struct {
	ctx         context.Context
	client      *http.Client
	allowed     func() bool
	token, repo string
	dir         *os.Root
}
type publishFile struct {
	name, path, mode, sample string
	size                     int64
	info                     os.FileInfo
}

func (s *Service) publishRecipe(ctx context.Context, id string, j *recipeJob, m M) (M, error) {
	if j != nil {
		j.mu.Lock()
		path := str(m, "artifact_path")
		valid := j.status == "completed" && j.artifact != "" && (path == "" || path == j.artifact)
		j.mu.Unlock()
		if !valid {
			return nil, errors.New("请先完成数据集生成")
		}
	}
	repo := str(m, "repo_id")
	desc := strings.TrimSpace(str(m, "description"))
	if !validRepo(repo) || desc == "" || utf8.RuneCountInString(desc) > 4000 {
		return nil, errors.New("请检查仓库 ID 和数据集说明")
	}
	path, _, err := s.recipeArtifact(id, str(m, "artifact_path"), "")
	if err != nil {
		return nil, err
	}
	dir, err := s.recipeDirectory(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	token := strings.TrimSpace(str(m, "hf_token"))
	if token == "" {
		token, err = s.auth((&http.Request{Header: http.Header{}}).WithContext(ctx), recipeHub)
		if err != nil {
			return nil, err
		}
	}
	if token == "" || strings.ContainsAny(token, "\x00\r\n") {
		return nil, errors.New("请提供可写入 Hugging Face 数据集的令牌")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	publisher := recipePublisher{ctx: ctx, client: providerClient, allowed: s.owner, token: token, repo: repo, dir: dir}
	if err = publisher.upload(desc, m["private"] != false); err != nil {
		return nil, err
	}
	return M{"success": true, "message": "数据集已发布", "url": recipeHub + "/datasets/" + repo}, nil
}

// Never follow redirects for writes. The HF bearer token is only used on
// explicit Hub API calls, not pre-signed storage URLs or mirrors.
func (p *recipePublisher) send(method, address, content string, data io.Reader, size int64, auth bool) (*http.Response, error) {
	if !p.allowed() {
		return nil, noAccess
	}
	u, e := url.Parse(address)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Port() != "" {
		return nil, badPublish
	}
	host := strings.ToLower(u.Hostname())
	if host != "huggingface.co" {
		if auth || !(strings.HasSuffix(host, ".huggingface.co") || strings.HasSuffix(host, ".hf.co") || strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".xethub.hf.co") || strings.HasSuffix(host, ".storage.googleapis.com")) {
			return nil, badPublish
		}
	}
	req, err := http.NewRequestWithContext(p.ctx, method, address, data)
	if err != nil {
		return nil, badPublish
	}
	if size >= 0 {
		req.ContentLength = size
	}
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	if content == lfsContent {
		req.Header.Set("Accept", lfsContent)
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	res, err := p.client.Do(req)
	if err != nil {
		if p.ctx.Err() != nil {
			return nil, p.ctx.Err()
		}
		return nil, errors.New("Hub 上传连接中断")
	}
	return res, nil
}
func (p *recipePublisher) api(method, path string, m M, content string, auth bool) (M, int, error) {
	var body io.Reader
	if m != nil {
		body = strings.NewReader(encode(m))
	}
	if strings.HasPrefix(path, "/") {
		path = recipeHub + path
	}
	res, e := p.send(method, path, content, body, -1, auth)
	if e != nil {
		return nil, 0, e
	}
	defer res.Body.Close()
	code := res.StatusCode
	if code < 200 || code >= 300 {
		return nil, code, fmt.Errorf("Hub 请求失败，HTTP %d", code)
	}
	if code == 204 {
		return M{}, code, nil
	}
	var data M
	if e = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&data); e != nil && e != io.EOF {
		return nil, code, badPublish
	}
	return data, code, nil
}

func (p *recipePublisher) upload(desc string, private bool) error {
	paths, e := recipeShards(p.dir, "")
	if e != nil {
		return e
	}
	if len(paths) > 10000 {
		return errors.New("单次发布最多 10000 个分片，请先合并批次")
	}
	files := make([]publishFile, len(paths))
	for i, path := range paths {
		f, e := openWorkspaceFile(p.dir, path)
		if e != nil {
			return e
		}
		st, e := f.Stat()
		if e != nil {
			f.Close()
			return e
		}
		sample, e := io.ReadAll(io.LimitReader(f, 512))
		f.Close()
		if e != nil {
			return e
		}
		files[i] = publishFile{name: "data/" + filepath.Base(path), path: path, size: st.Size(), info: st, sample: base64.StdEncoding.EncodeToString(sample)}
	}
	owner, name, _ := strings.Cut(p.repo, "/")
	_, code, e := p.api("POST", "/api/repos/create", M{"type": "dataset", "name": name, "organization": owner, "private": private}, "application/json", true)
	root := "/api/datasets/" + p.repo
	if code == 409 {
		info, _, err := p.api("GET", root, nil, "", true)
		if err != nil {
			return err
		}
		if private && info["private"] != true {
			return errors.New("该仓库已存在且未确认是私有仓库，请检查可见性后重试")
		}
	} else if e != nil {
		return e
	}
	for i := 0; i < len(files); i += 256 {
		batch := files[i:min(len(files), i+256)]
		rows := []M{}
		for _, file := range batch {
			rows = append(rows, M{"path": file.name, "size": file.size, "sample": file.sample})
		}
		resp, _, err := p.api("POST", root+"/preupload/main", M{"files": rows}, "application/json", true)
		if err != nil {
			return err
		}
		modes := map[string]string{}
		for _, item := range list(resp["files"]) {
			m := obj(item)
			if m["shouldIgnore"] == true {
				return errors.New("目标仓库忽略了部分 Parquet 文件，请检查仓库规则")
			}
			modes[str(m, "path")] = str(m, "uploadMode")
		}
		for k, file := range batch {
			mode := modes[file.name]
			if mode != "lfs" && mode != "regular" {
				return badPublish
			}
			batch[k].mode = mode
		}
	}
	var payload bytes.Buffer
	enc := json.NewEncoder(&payload)
	enc.Encode(M{"key": "header", "value": M{"summary": "上传 BQTrain 生成的数据集", "description": ""}})
	card := "# " + p.repo + "\n\n" + desc + "\n"
	enc.Encode(M{"key": "file", "value": M{"path": "README.md", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(card))}})
	for _, file := range files {
		item, err := p.operation(file)
		if err != nil {
			return err
		}
		if e = enc.Encode(item); e != nil {
			return e
		}
		if payload.Len() > 48<<20 {
			return errors.New("Hub 普通文件提交过大，请使用支持 LFS 的数据集仓库")
		}
	}
	res, e := p.send("POST", recipeHub+root+"/commit/main", "application/x-ndjson", &payload, int64(payload.Len()), true)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Hub 保存数据失败，HTTP %d", res.StatusCode)
	}
	var commit M
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&commit) != nil || str(commit, "commitOid") == "" {
		return errors.New("未能确认上传结果，请检查仓库记录")
	}
	return nil
}

func (p *recipePublisher) operation(file publishFile) (M, error) {
	f, e := openWorkspaceFile(p.dir, file.path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(st, file.info) || st.Size() != file.size || !st.ModTime().Equal(file.info.ModTime()) {
		return nil, errors.New("待发布的文件已更改")
	}
	if file.mode == "regular" {
		if file.size > 32<<20 {
			return nil, errors.New("大分片需要 Git LFS")
		}
		data, err := io.ReadAll(io.LimitReader(f, file.size))
		if err != nil || int64(len(data)) != file.size {
			return nil, errors.New("无法读取分片")
		}
		return M{"key": "file", "value": M{"path": file.name, "encoding": "base64", "content": base64.StdEncoding.EncodeToString(data)}}, nil
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, file.size); err != nil {
		return nil, err
	}
	oid := fmt.Sprintf("%x", h.Sum(nil))
	item := M{"size": file.size, "oid": oid}
	res, _, e := p.api("POST", "/datasets/"+p.repo+".git/info/lfs/objects/batch", M{"operation": "upload", "transfers": []string{"basic", "multipart"}, "hash_algo": "sha256", "ref": M{"name": "main"}, "objects": []M{item}}, lfsContent, true)
	if e != nil {
		return nil, e
	}
	objects := list(res["objects"])
	if len(objects) != 1 {
		return nil, badPublish
	}
	row := obj(objects[0])
	if row["oid"] != oid || row["error"] != nil || int64(num(row, "size")) != file.size {
		return nil, badPublish
	}
	if row["actions"] != nil {
		actions := obj(row["actions"])
		upload := obj(actions["upload"])
		href := str(upload, "href")
		header := obj(upload["header"])
		if header["chunk_size"] != nil {
			chunk, err := strconv.ParseInt(fmt.Sprint(header["chunk_size"]), 10, 64)
			if err != nil || chunk <= 0 || (file.size-1)/chunk >= 10000 {
				return nil, badPublish
			}
			parts := []M{}
			for off := int64(0); off < file.size; off += chunk {
				n := len(parts) + 1
				etag, err := p.put(f, str(header, strconv.Itoa(n)), off, min(chunk, file.size-off))
				if err != nil {
					return nil, err
				}
				if etag == "" {
					return nil, badPublish
				}
				parts = append(parts, M{"partNumber": n, "etag": etag})
			}
			if _, _, err = p.api("POST", href, M{"oid": oid, "parts": parts}, lfsContent, false); err != nil {
				return nil, err
			}
		} else if _, e = p.put(f, href, 0, file.size); e != nil {
			return nil, e
		}
		if actions["verify"] != nil {
			verify := str(obj(actions["verify"]), "href")
			if !strings.HasPrefix(verify, recipeHub+"/") {
				return nil, badPublish
			}
			if _, _, e = p.api("POST", verify, item, "application/json", true); e != nil {
				return nil, e
			}
		}
	}
	return M{"key": "lfsFile", "value": M{"path": file.name, "algo": "sha256", "oid": oid, "size": file.size}}, nil
}

func (p *recipePublisher) put(f *os.File, href string, offset, size int64) (string, error) {
	res, e := p.send("PUT", href, "", io.NewSectionReader(f, offset, size), size, false)
	if e != nil {
		return "", e
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("Hub 写入分片失败，HTTP %d", res.StatusCode)
	}
	return res.Header.Get("ETag"), nil
}
