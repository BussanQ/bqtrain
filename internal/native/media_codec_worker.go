package native

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

func clipExtension(data []byte) string {
	for _, ext := range []string{".mp4", ".webm", ".avi"} {
		if validClip(bytes.NewReader(data), "source"+ext) {
			return ext
		}
	}
	return ""
}

// Use only formats identified by Go. Never let a supplied filename, extension,
// or path pick an arbitrary libav demuxer or input protocol.
func (s *Service) videoCodec(ctx context.Context, input, output, op string, options M) (M, error) {
	if s.TrainingPython() == "" {
		return nil, errors.New("请配置含 PyAV 的独立计算环境或安装 FFmpeg 和 ffprobe")
	}
	f, e := os.Open(input)
	if e != nil {
		return nil, e
	}
	raw := make([]byte, 12)
	_, e = io.ReadFull(f, raw)
	f.Close()
	ext := clipExtension(raw)
	if e != nil || ext == "" {
		return nil, errors.New("请提供 MP4、MOV、WebM、MKV 或 AVI 视频")
	}
	if filepath.Ext(input) != ext {
		withExt := input + ext
		if e = os.Rename(input, withExt); e != nil {
			return nil, e
		}
		defer os.Rename(withExt, input)
		input = withExt
	}
	cfg := M{"input": input, "output": output, "operation": op}
	for _, key := range []string{"start", "end", "max_px"} {
		if options[key] != nil {
			cfg[key] = options[key]
		}
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
	defer stop()
	result, e := s.runWorker(ctx, "media-convert", cfg, nil, nil)
	if e != nil {
		return nil, e
	}
	if op == "probe" || op == "mp4" || op == "webm" {
		if num(result, "width") <= 0 || num(result, "height") <= 0 || mediaFloat(result, "duration_s", 0) <= 0 ||
			mediaFloat(result, "fps", 0) <= 0 {
			return nil, errors.New("未找到有效视频")
		}
	}
	delete(result, "event")
	return result, nil
}
func (s *Service) saveEncodedVideo(ctx context.Context, meta, info M, path string) (M, error) {
	for _, key := range []string{"num_frames", "duration_s", "fps", "width", "height", "has_audio"} {
		if info[key] != nil {
			meta[key] = info[key]
		}
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	if !validClip(f, "result.mp4") {
		return nil, errors.New("输出不是有效的 MP4 影片")
	}
	if _, e = f.Seek(0, io.SeekStart); e != nil {
		return nil, e
	}
	return s.saveMedia(ctx, "video", meta, f)
}
