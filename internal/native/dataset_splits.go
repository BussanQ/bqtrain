package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

func datasetPayload(name string) bool {
	for _, component := range strings.Split(name, "/") {
		if strings.HasPrefix(component, ".") || strings.HasPrefix(component, "__") {
			return false
		}
	}
	base := strings.ToLower(path.Base(name))
	switch base {
	case "readme.md", "license", "license.md", "license.txt", "dataset_info.json", "dataset_infos.json", "dataset_dict.json", "config.json", "metadata.yaml", "dummy_data.zip", "desktop.ini", "thumbs.db":
		return false
	}
	return !strings.HasSuffix(base, ".py") && !strings.HasSuffix(base, ".md") && !strings.HasSuffix(base, ".pyc") && !strings.HasSuffix(base, ".cff")
}

func datasetReadable(name string) bool {
	if !datasetPayload(name) || !safeFile(name) {
		return false
	}
	name = strings.ToLower(name)
	switch path.Ext(name) {
	case ".parquet", ".arrow":
		return true
	case ".gz", ".gzip":
		name = strings.TrimSuffix(name, path.Ext(name))
	}
	switch path.Ext(name) {
	case ".csv", ".tsv", ".json", ".jsonl", ".ndjson", ".txt":
		return true
	}
	return false
}

func datasetCard(contents []byte, standaloneYAML bool) M {
	var card M
	if len(contents) > 2<<20 {
		return nil
	}
	if standaloneYAML {
		if yaml.Unmarshal(contents, &card) != nil {
			return nil
		}
		return card
	}
	if json.Unmarshal(contents, &card) == nil {
		return card
	}
	// HF repositories generally declare data_files in README front matter.
	contents = bytes.ReplaceAll(contents, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(contents, []byte("---\n")) {
		return nil
	}
	body, _, ok := bytes.Cut(contents[4:], []byte("\n---"))
	if !ok || yaml.Unmarshal(body, &card) != nil {
		return nil
	}
	return card
}

type datasetSplit struct {
	Dataset  string `json:"dataset"`
	Config   string `json:"config"`
	Split    string `json:"split"`
	files    []file
	patterns []string
	total    int64
	revision string
}

func datasetOption(name string) bool {
	return len(name) <= 128 && name != "." && !strings.Contains(name, "..") && !strings.ContainsAny(name, "/\\<>:*?\"\t\r\n\x00")
}

var datasetSplitName = regexp.MustCompile(`(?i)(?:^|[/._ 0-9-])(train|training|test|testing|validation|valid|val|dev|eval|evaluation)(?:[/._ 0-9-]|$)`)
var datasetNamedShard = regexp.MustCompile(`^data/([\w.]+)-[0-9]{5}-of-[0-9]{5}[^/]*\.[^/]+$`)

func inferDatasetSplit(name string) (config, split string) {
	config, split = "default", "train"
	if match := datasetNamedShard.FindStringSubmatch(name); len(match) > 0 {
		return config, match[1]
	}
	if match := datasetSplitName.FindStringSubmatch(name); len(match) > 0 {
		switch strings.ToLower(match[1]) {
		case "test", "testing", "eval", "evaluation":
			split = "test"
		case "train", "training":
		default:
			split = "validation"
		}
	}
	// Config directories are normally <config>/train-* or data/<config>/train-*.
	parent := path.Dir(strings.TrimPrefix(name, "data/"))
	if parent != "." && parent != "data" && datasetOption(parent) && !datasetSplitName.MatchString(parent) {
		config = parent
	}
	return
}

// Match card patterns against manifest members only. No pattern is ever passed
// to the local filesystem. "**" spans zero or more path components.
func datasetMatch(pattern, name string) bool {
	pattern = strings.TrimPrefix(pattern, "./")
	if !strings.Contains(pattern, "**") {
		ok, _ := path.Match(pattern, name)
		return ok
	}
	names := strings.Split(name, "/")
	reachable := make([]bool, len(names)+1)
	reachable[0] = true
	for _, part := range strings.Split(pattern, "/") {
		if part == "**" {
			for i := range names {
				reachable[i+1] = reachable[i+1] || reachable[i]
			}
			continue
		}
		for i := len(names) - 1; i >= 0; i-- {
			ok, _ := path.Match(part, names[i])
			reachable[i+1] = reachable[i] && ok
		}
		reachable[0] = false
	}
	return reachable[len(names)]
}

func datasetSplits(repo string, members []file, card M) ([]*datasetSplit, error) {
	var splits []*datasetSplit
	index := map[[2]string]*datasetSplit{}
	entry := func(config, split string) *datasetSplit {
		if config == "" {
			config = "default"
		}
		if split == "" {
			split = "train"
		}
		key := [2]string{config, split}
		if v := index[key]; v != nil {
			return v
		}
		if !datasetOption(config) || !datasetOption(split) || len(index) >= 2048 {
			return nil
		}
		v := &datasetSplit{Dataset: repo, Config: config, Split: split, total: -1}
		index[key] = v
		splits = append(splits, v)
		return v
	}
	asList := func(v any) []any {
		if a, ok := v.([]any); ok {
			return a
		}
		return []any{v}
	}
	var declared []*datasetSplit
	patternCount := 0
	addPath := func(config, split string, paths any) {
		p := entry(config, split)
		if p == nil {
			return
		}
		for _, v := range asList(paths) {
			if glob, ok := v.(string); ok && glob != "" && len(glob) <= 1024 {
				if len(p.patterns) == 0 {
					declared = append(declared, p)
				}
				p.patterns = append(p.patterns, glob)
				patternCount++
			}
		}
	}
	for _, item := range list(card["configs"]) {
		v := obj(item)
		config := str(v, "config_name")
		if v["data_files"] == nil {
			continue
		}
		if files, ok := v["data_files"].(M); ok {
			for _, split := range slices.Sorted(maps.Keys(files)) {
				addPath(config, split, files[split])
			}
		} else {
			for _, file := range asList(v["data_files"]) {
				if name, ok := file.(string); ok {
					addPath(config, "train", name)
				} else {
					addPath(config, str(obj(file), "split"), obj(file)["path"])
				}
			}
		}
	}
	addInfo := func(config string, meta M) {
		if c := str(meta, "config_name"); c != "" {
			config = c
		}
		add := func(split string, v M) {
			p := entry(config, split)
			if p != nil && v["num_examples"] != nil {
				p.total = int64(num(v, "num_examples"))
			}
		}
		if parts, ok := meta["splits"].(M); ok {
			for _, name := range slices.Sorted(maps.Keys(parts)) {
				add(name, obj(parts[name]))
			}
		} else {
			for _, part := range list(meta["splits"]) {
				add(str(obj(part), "name"), obj(part))
			}
		}
	}
	raw := card["dataset_info"]
	if configs, ok := raw.(M); ok && configs["splits"] == nil {
		for _, config := range slices.Sorted(maps.Keys(configs)) {
			addInfo(config, obj(configs[config]))
		}
	} else {
		for _, info := range asList(raw) {
			addInfo("", obj(info))
		}
	}
	if patternCount > 5000 || patternCount*len(members) > 10_000_000 {
		return nil, errors.New("数据集的分片规则过多")
	}
	onlyConfig := ""
	if len(index) != 0 {
		onlyConfig = splits[0].Config
		for _, p := range splits {
			if p.Config != onlyConfig {
				onlyConfig = ""
				break
			}
		}
	}
	for _, f := range members {
		if !datasetReadable(f.Name) || f.Size == 0 {
			continue
		}
		for _, p := range declared {
			for _, pattern := range p.patterns {
				if datasetMatch(pattern, f.Name) {
					p.files = append(p.files, f)
					break
				}
			}
		}
		if len(declared) > 0 {
			continue
		}
		config, split := inferDatasetSplit(f.Name)
		if onlyConfig != "" {
			config = onlyConfig
		}
		// dataset_info can name a nonstandard split such as "exam" even
		// without configs.data_files. Match its filename or parent exactly.
		if index[[2]string{config, split}] == nil || split == "train" {
			base := path.Base(f.Name)
			for _, name := range []string{strings.SplitN(base, ".", 2)[0], path.Base(path.Dir(f.Name))} {
				if index[[2]string{config, name}] != nil {
					split = name
					break
				}
			}
		}
		p := entry(config, split)
		if p != nil {
			p.files = append(p.files, f)
		}
	}
	for _, p := range splits {
		sort.Slice(p.files, func(i, j int) bool { return p.files[i].Name < p.files[j].Name })
	}
	sortDatasetSplits(splits)
	if len(splits) == 0 {
		return nil, errors.New("没有可直接读取的数据文件，请选择 JSON、JSONL、CSV、TSV、TXT、Parquet 或 Arrow 数据集")
	}
	return splits, nil
}

func sortDatasetSplits(splits []*datasetSplit) {
	order := map[string]int{"train": 3, "validation": 2, "test": 1}
	sort.Slice(splits, func(i, j int) bool {
		a, b := splits[i], splits[j]
		if a.Config != b.Config {
			return a.Config == "default" || b.Config != "default" && a.Config < b.Config
		}
		if order[a.Split] != order[b.Split] {
			return order[a.Split] > order[b.Split]
		}
		return a.Split < b.Split
	})
}

func selectDatasetSplit(splits []*datasetSplit, subset, split string) (*datasetSplit, error) {
	if len(splits) == 0 {
		return nil, errors.New("未找到数据集分片")
	}
	if subset == "" {
		subset = splits[0].Config
	}
	if split == "" {
		split = "train"
	}
	for _, item := range splits {
		if item.Config == subset && item.Split == split {
			return item, nil
		}
	}
	switch split {
	case "val", "valid", "validation", "eval":
		for _, item := range splits {
			if item.Config == subset && (item.Split == "val" || item.Split == "valid" || item.Split == "validation") {
				return item, nil
			}
		}
	}
	return nil, errors.New("此数据集没有所选的子集或分割")
}
