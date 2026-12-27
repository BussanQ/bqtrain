package native

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Only probe on a user request. Importing the optional quantizers can take
// several seconds and is never a prerequisite for opening the workspace.
func (s *Service) probeCompression(parent context.Context) (M, error) {
	select {
	case s.training.preview <- struct{}{}:
		defer func() { <-s.training.preview }()
	default:
		return nil, errors.New("正在检查计算环境，请稍后再试")
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	return s.runWorker(ctx, "compression-probe", M{}, nil, nil)
}

func (s *Service) validateCompression(item M) error {
	if item["kind"] != "merged" || item["reap"] != nil || str(item, "format_type") == "4-bit (FP4)" {
		return errors.New("压缩导出需要未裁剪的 16 位合并模型")
	}
	if item["install_missing_dependencies"] == true {
		return errors.New("请先配置独立压缩环境，导出时不会安装依赖")
	}
	switch str(item, "compressed_method") {
	case "torchao_fp8", "torchao_int8", "w8a8", "w4a16", "fp8", "mxfp4", "mxfp8":
		return nil
	case "fp8_static", "nvfp4":
		file := str(item, "calibration_dataset")
		if !filepath.IsAbs(file) || s.localDataset(s.ctx, newDatasetRows(1, false), file) != nil {
			return errors.New("请使用文件选择器指定本地量化校准数据")
		}
		if item["num_calibration_samples"] == nil ||
			validateRange(item, "num_calibration_samples", 8, 4096, true) != nil {
			return errors.New("量化校准样本数应为 8 至 4096")
		}
		return nil
	}
	return errors.New("未知的模型压缩方法")
}

// A batch reuses one private FP16 snapshot. Only the merge worker receives
// Hub credentials. The compression worker reads the snapshot offline.
func (s *Service) stageCompression(ctx context.Context, source string, item M, started func(int)) (string, error) {
	dir, err := os.MkdirTemp(s.root, ".merged-")
	if err != nil {
		return "", err
	}
	config := M{"kind": "merged", "source": source, "output": dir, "hf_token": item["hf_token"],
		"options": M{"_load": item["_load"], "_compress": true, "format_type": "16-bit (FP16)"}}
	_, err = s.runWorker(ctx, "export", config, started, nil)
	if err == nil && !trainedWeights(dir) {
		err = errors.New("合并权重不完整，无法开始压缩")
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func (s *Service) compressModel(ctx context.Context, item M, dir string, started func(int)) error {
	method := str(item, "compressed_method")
	config := M{"method": method, "source": item["_staged"], "output": dir}
	if method == "fp8_static" || method == "nvfp4" {
		length := num(obj(item["_load"]), "max_seq_length")
		if length == 0 {
			length = 2048
		}
		config["calibration"] = item["calibration_dataset"]
		config["samples"] = item["num_calibration_samples"]
		config["max_seq_length"] = length
	}
	if _, err := s.runWorker(ctx, "compress", config, started, nil); err != nil {
		return err
	}
	if !trainedWeights(dir) || len(obj(configAt(join(dir, "config.json"))["quantization_config"])) == 0 {
		return errors.New("压缩产物缺少权重或量化配置")
	}
	return nil
}
