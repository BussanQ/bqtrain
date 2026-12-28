package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Executable names are fixed here. Model names, prompts and uploaded files
// never affect executable selection and command lines are not shell-evaluated.
func mediaBinary(name string) string {
	if name == "say" || name == "afconvert" {
		if runtime.GOOS != "darwin" {
			return ""
		}
		path, _ := exec.LookPath(filepath.Join("/usr/bin", name))
		return path
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range []string{os.Getenv("BQTRAIN_MEDIA_BIN"), "/opt/homebrew/bin", "/usr/local/bin"} {
		if !filepath.IsAbs(dir) {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path
		}
	}
	path, err := exec.LookPath(name)
	if err == nil && filepath.IsAbs(path) {
		return path
	}
	return ""
}

func mediaEngines() M {
	found := M{}
	for _, exe := range []string{"ffmpeg", "ffprobe", "sd-cli", "whisper-cli", "say"} {
		found[exe] = mediaBinary(exe) != ""
	}
	return found
}

type mediaBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *mediaBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, errMediaSize
	}
	return b.buf.Write(p)
}

// Limit stdout and discard stderr (tools can echo private text or filenames).
// Child processes receive no credentials from the desktop environment.
func mediaExec(ctx context.Context, dir, tool string, in io.Reader, args ...string) ([]byte, error) {
	stdout := &mediaBuffer{limit: mediaJSONMax}
	if err := mediaRun(ctx, dir, tool, in, stdout, args...); err != nil {
		return nil, err
	}
	return stdout.buf.Bytes(), nil
}

func mediaRun(ctx context.Context, dir, tool string, in io.Reader, dst io.Writer, args ...string) error {
	exe := mediaBinary(tool)
	if exe == "" {
		return fmt.Errorf("未找到 %s，请将独立程序放入 BQTRAIN_MEDIA_BIN 或系统 PATH", tool)
	}
	return runMediaExecutable(ctx, dir, tool, exe, in, dst, args...)
}

func runMediaExecutable(ctx context.Context, dir, tool, exe string, in io.Reader, dst io.Writer, args ...string) error {
	if !filepath.IsAbs(exe) {
		return errors.New("未找到本机媒体工具")
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	hostenv.IsolateProcess(cmd)
	cmd.Dir = dir
	cmd.Env = []string{}
	cmd.WaitDelay = 2 * time.Second
	for _, v := range []string{"HOME", "TMPDIR", "PATH", "TEMP", "LANG", "LC_ALL", "USERPROFILE", "SystemRoot", "CUDA_VISIBLE_DEVICES", "DYLD_LIBRARY_PATH", "LD_LIBRARY_PATH"} {
		if s, ok := os.LookupEnv(v); ok {
			cmd.Env = append(cmd.Env, v+"="+s)
		}
	}
	if tool == "audio.cpp" {
		cmd.Env = append(cmd.Env, engines.AudioEnvironment(exe)...)
	}
	cmd.Stdin = in
	cmd.Stdout = dst
	if tool == "sd-cli" {
		cmd.Stderr = dst
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s 处理失败，请检查文件、模型和参数是否兼容", tool)
	}
	return nil
}

func mediaTemp(dir, name string, src io.Reader, limit int64) (string, error) {
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(src, limit+1))
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n < 1 || n > limit {
		return "", errMediaSize
	}
	return path, nil
}

func readMediaOutput(path string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openMediaFile(root, filepath.Base(path), limit)
	if err != nil {
		return nil, errors.New("媒体引擎未生成有效文件")
	}
	defer f.Close()
	return mediaRead(f, limit)
}

const ffInputs = "wav,mp3,flac,ogg,webm,matroska,mov,mp4,m4a,3gp,3g2,mj2,aac,aiff,avi,mpeg,mpegts,asf,amr,caf,w64,opus"

// For untrusted containers exclude playlist, subtitle and nested URL demuxers.
// Names and filters are application-generated and refer to private temp files.
func ffmpegMedia(ctx context.Context, dir, src string, args ...string) error {
	base := []string{
		"-nostdin",
		"-v",
		"error",
		"-y",
		"-threads",
		"2",
		"-max_alloc",
		"268435456",
		"-protocol_whitelist",
		"file",
		"-format_whitelist",
		ffInputs,
		"-i",
		src,
		"-map_metadata",
		"-1",
		"-sn",
		"-dn",
		"-threads",
		"2",
	}
	_, err := mediaExec(ctx, dir, "ffmpeg", nil, append(base, args...)...)
	return err
}

func decodeMediaImage(b []byte) (image.Image, error) {
	conf, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || conf.Width <= 0 || conf.Height <= 0 || conf.Width > 16384 || conf.Height > 16384 ||
		int64(conf.Width)*int64(conf.Height) > 40_000_000 {
		return nil, errors.New("图片格式无效或尺寸过大")
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	return img, err
}

func encodeMediaPNG(img image.Image) ([]byte, error) {
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func resizeMedia(img image.Image, width, height int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

func mediaThumb(src io.Reader, maxSize int) ([]byte, error) {
	b, err := mediaRead(src, mediaPictureMax)
	if err != nil {
		return nil, err
	}
	img, err := decodeMediaImage(b)
	if err != nil {
		return nil, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if d := max(w, h); d > maxSize {
		img = resizeMedia(img, max(1, w*maxSize/d), max(1, h*maxSize/d))
	}
	var out bytes.Buffer
	if err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 86}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func mediaBase64(value string, limit int64) ([]byte, error) {
	if strings.HasPrefix(value, "data:") {
		header, payload, ok := strings.Cut(value, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return nil, errors.New("媒体编码无效")
		}
		value = payload
	}
	if int64(len(value)) > (limit+2)/3*4 {
		return nil, errMediaSize
	}
	b, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(b) == 0 || int64(len(b)) > limit {
		return nil, errors.New("媒体编码无效")
	}
	return b, nil
}

type mediaWave struct {
	rate, channels int
	pcm            []byte // Signed 16-bit little-endian interleaved samples.
}

func (wav mediaWave) duration() float64 {
	return float64(len(wav.pcm)) / float64(2*wav.channels*wav.rate)
}
func (wav mediaWave) meta() M {
	return M{"duration_s": wav.duration(), "channels": wav.channels, "sample_rate": wav.rate}
}

// Decode the RIFF chunks explicitly. Microphone recordings, afconvert and
// model servers may place LIST, FLLR or JUNK before the data chunk.
func readMediaWave(b []byte) (mediaWave, error) {
	invalid := errors.New("WAV 结构或采样格式无效")
	var wave mediaWave
	if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return wave, invalid
	}
	le := binary.LittleEndian
	for rest := b[12:]; len(rest) >= 8; {
		id, n := string(rest[:4]), int64(le.Uint32(rest[4:8]))
		rest = rest[8:]
		if n > int64(len(rest)) {
			return wave, invalid
		}
		block := rest[:n]
		switch id {
		case "fmt ":
			if len(block) < 16 || le.Uint16(block) != 1 || le.Uint16(block[14:]) != 16 {
				return wave, invalid
			}
			wave.channels = int(le.Uint16(block[2:]))
			wave.rate = int(le.Uint32(block[4:]))
			if wave.channels < 1 || wave.channels > 8 || wave.rate < 1000 || wave.rate > 384000 ||
				int(le.Uint16(block[12:])) != wave.channels*2 {
				return wave, invalid
			}
		case "data":
			if wave.rate == 0 || len(block) == 0 || len(block)%(wave.channels*2) != 0 {
				return wave, invalid
			}
			wave.pcm = block
			return wave, nil
		}
		if n&1 != 0 {
			n++
		}
		if n > int64(len(rest)) {
			break
		}
		rest = rest[n:]
	}
	return wave, invalid
}

func (wav mediaWave) bytes() []byte {
	b := make([]byte, 44, len(wav.pcm)+44)
	le := binary.LittleEndian
	copy(b, "RIFF")
	le.PutUint32(b[4:], uint32(len(wav.pcm)+36))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], uint16(wav.channels))
	le.PutUint32(b[24:], uint32(wav.rate))
	le.PutUint32(b[28:], uint32(2*wav.rate*wav.channels))
	le.PutUint16(b[32:], uint16(wav.channels*2))
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(len(wav.pcm)))
	return append(b, wav.pcm...)
}

func (wav mediaWave) analyze() M {
	info := wav.meta()
	var clipped, peak int
	var sum float64
	for i := 0; i < len(wav.pcm); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(wav.pcm[i:])))
		if v >= 32767 || v <= -32768 {
			clipped++
		}
		peak = max(peak, v, -v)
		sum += float64(v * v)
	}
	info["clipped_samples"] = clipped
	if peak > 0 {
		info["peak_dbfs"] = 20 * math.Log10(float64(peak)/32768)
		info["rms_dbfs"] = 10 * math.Log10(sum/float64(len(wav.pcm)/2)/(32768*32768))
	}
	return info
}

func (wav mediaWave) mono(rate int, maxFrames int) mediaWave {
	n := len(wav.pcm) / 2 / wav.channels
	count := min(maxFrames, max(1, int(float64(n)*float64(rate)/float64(wav.rate))))
	out := mediaWave{rate, 1, make([]byte, count*2)}
	sample := func(index int) int {
		sum := 0
		for c := 0; c < wav.channels; c++ {
			sum += int(int16(binary.LittleEndian.Uint16(wav.pcm[(index*wav.channels+c)*2:])))
		}
		return sum / wav.channels
	}
	for i := 0; i < count; i++ {
		x := float64(i) * float64(wav.rate) / float64(rate)
		lo := min(n-1, int(x))
		start, end := sample(lo), sample(min(lo+1, n-1))
		v := float64(start) + float64(end-start)*(x-float64(lo))
		binary.LittleEndian.PutUint16(out.pcm[i*2:], uint16(int16(v)))
	}
	return out
}

func decodeMediaSound(ctx context.Context, b []byte) (mediaWave, error) {
	if w, e := readMediaWave(b); e == nil {
		return w, nil
	}
	var empty mediaWave
	dir, err := os.MkdirTemp("", "bq-audio-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(dir)
	source, err := mediaTemp(dir, "source", bytes.NewReader(b), mediaSoundMax)
	if err != nil {
		return empty, err
	}
	dst := filepath.Join(dir, "decoded.wav")
	if mediaBinary("ffmpeg") != "" {
		err = ffmpegMedia(
			ctx,
			dir,
			source,
			"-vn",
			"-map",
			"0:a:0",
			"-ac",
			"2",
			"-ar",
			"44100",
			"-c:a",
			"pcm_s16le",
			"-fs",
			strconv.Itoa(mediaSoundMax+65536),
			dst,
		)
	} else if runtime.GOOS == "darwin" {
		_, err = mediaExec(ctx, dir, "afconvert", nil, "-f", "WAVE", "-d", "LEI16", source, dst)
	} else {
		return empty, errors.New("请上传 16 位 PCM WAV 或配置 FFmpeg 解码其他音频")
	}
	if err != nil {
		return empty, err
	}
	b, err = readMediaOutput(dst, mediaSoundMax)
	if err != nil {
		return empty, err
	}
	return readMediaWave(b)
}

func probeMediaVideo(ctx context.Context, dir, path string) (M, error) {
	out, err := mediaExec(
		ctx,
		dir,
		"ffprobe",
		nil,
		"-v",
		"error",
		"-protocol_whitelist",
		"file",
		"-format_whitelist",
		ffInputs,
		"-select_streams",
		"v:0",
		"-show_entries",
		"stream=width,height,duration,nb_frames,avg_frame_rate:format=duration",
		"-of",
		"json",
		path,
	)
	if err != nil {
		return nil, err
	}
	var meta struct {
		Streams []struct {
			Width, Height int
			Rate          string `json:"avg_frame_rate"`
			Frames        string `json:"nb_frames"`
			Duration      string
		}
		Format struct{ Duration string }
	}
	if json.Unmarshal(out, &meta) != nil || len(meta.Streams) != 1 {
		return nil, errors.New("找不到可用的视频轨道")
	}
	stream := meta.Streams[0]
	duration, _ := strconv.ParseFloat(stream.Duration, 64)
	if duration <= 0 {
		duration, _ = strconv.ParseFloat(meta.Format.Duration, 64)
	}
	a, b, _ := strings.Cut(stream.Rate, "/")
	n, _ := strconv.ParseFloat(a, 64)
	d, _ := strconv.ParseFloat(b, 64)
	fps := n / max(1, d)
	if !(duration > 0 && duration <= 86400 && fps > 0 && fps <= 1000 && stream.Width > 0 && stream.Width <= 16384 && stream.Height > 0 && stream.Height <= 16384 && int64(stream.Width)*int64(stream.Height) <= 40_000_000) {
		return nil, errors.New("视频参数无效或超出处理范围")
	}
	count, _ := strconv.Atoi(stream.Frames)
	if count < 1 {
		count = max(1, int(math.Round(fps*duration)))
	}
	return M{"width": stream.Width, "height": stream.Height, "fps": fps, "duration_s": duration, "num_frames": count}, nil
}
