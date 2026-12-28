package recognize

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var langName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{1,35}$`)

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("识别输出过大")
	}
	return b.Buffer.Write(p)
}
func command(ctx context.Context, name string, data []byte, limit int, args ...string) ([]byte, error) {
	exe, e := exec.LookPath(name)
	if e != nil || !filepath.IsAbs(exe) {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = []string{"OMP_THREAD_LIMIT=2", "LC_ALL=C"}
	for _, key := range []string{"TESSDATA_PREFIX", "SystemRoot", "HOME", "USERPROFILE", "TMPDIR", "TMP", "TEMP", "PATH"} {
		if v := os.Getenv(key); v != "" {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	buf := limitedBuffer{limit: limit}
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = &buf
	cmd.WaitDelay = 3 * time.Second
	if e = cmd.Run(); e != nil {
		return nil, fmt.Errorf("请检查本机识别引擎与语言包 %s", name)
	}
	return buf.Bytes(), nil
}
func inspectPortable(ctx context.Context) Status {
	result := Status{Languages: []string{}}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, e := command(ctx, "tesseract", nil, 65536, "--list-langs")
	if e != nil {
		return result
	}
	for _, line := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(line)
		if langName.MatchString(name) && name != "osd" && name != "equ" {
			result.Languages = append(result.Languages, name)
		}
	}
	result.Available = len(result.Languages) > 0
	if result.Available {
		result.Engine = "tesseract"
	}
	_, a := exec.LookPath("pdftoppm")
	_, b := exec.LookPath("pdfinfo")
	result.PDF = result.Available && a == nil && b == nil
	return result
}
func portablePageCount(ctx context.Context, data []byte) int {
	out, e := command(ctx, "pdfinfo", data, 1<<20, "-")
	if e != nil {
		return 0
	}
	for _, line := range strings.Split(string(out), "\n") {
		if digits, ok := strings.CutPrefix(line, "Pages:"); ok {
			count, _ := strconv.Atoi(strings.TrimSpace(digits))
			return count
		}
	}
	return 0
}
func portableRead(ctx context.Context, input []byte, page int, language string, installed []string) ([]Box, error) {
	if page != 0 {
		var e error
		index := strconv.Itoa(page)
		input, e = command(
			ctx,
			"pdftoppm",
			input,
			32<<20,
			"-f",
			index,
			"-l",
			index,
			"-singlefile",
			"-scale-to",
			"2400",
			"-png",
			"-",
		)
		if e != nil {
			return nil, e
		}
	}
	if language == "" {
		for _, id := range []string{"chi_sim", "eng"} {
			if slices.Contains(installed, id) {
				if language != "" {
					language += "+"
				}
				language += id
			}
		}
		if language == "" {
			language = installed[0]
		}
	}
	tsv, e := command(ctx, "tesseract", input, 8<<20, "stdin", "stdout", "-l", language, "tsv")
	if e != nil {
		return nil, e
	}
	return linesTSV(tsv), nil
}

func linesTSV(raw []byte) []Box {
	var width, height float64
	var output []Box
	prev := ""
	for _, line := range strings.Split(string(raw), "\n") {
		columns := strings.SplitN(line, "\t", 12)
		if len(columns) != 12 {
			continue
		}
		value := func(i int) float64 { n, _ := strconv.ParseFloat(columns[i], 64); return n }
		if columns[0] == "1" {
			width, height = value(8), value(9)
			continue
		}
		word := strings.TrimSpace(columns[11])
		if columns[0] != "5" || word == "" || width <= 0 || height <= 0 {
			continue
		}
		key := strings.Join(columns[1:5], ".")
		b := Box{word, value(6) / width, value(7) / height, value(8) / width, value(9) / height, value(10) / 100}
		if prev != key {
			output = append(output, b)
			prev = key
		} else {
			a := &output[len(output)-1]
			x, y := math.Min(a.X, b.X), math.Min(a.Y, b.Y)
			a.Width, a.Height = math.Max(a.X+a.Width, b.X+b.Width)-x, math.Max(a.Y+a.Height, b.Y+b.Height)-y
			a.X, a.Y = x, y
			a.Confidence = math.Min(a.Confidence, b.Confidence)
			a.Text += " " + word
		}
	}
	return output
}
