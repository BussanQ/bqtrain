package engines

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"bqtrain/internal/hostenv"
)

const audioBase = "https://github.com/0xShug0/audio.cpp/releases/download/v0.9.9/"
const whisperSource = "https://codeload.github.com/ggml-org/whisper.cpp/tar.gz/refs/tags/v1.9.6"

func (p Platform) mediaRelease(id string) Release {
	r := Release{ID: id, Profile: p.OS + "-" + p.Arch, System: p.OS}
	if p.OS != "darwin" && p.OS != "windows" && p.OS != "linux" || p.Arch != "amd64" && p.Arch != "arm64" {
		r.Reason = "此平台需要手动配置音频工具"
	}
	if id == Whisper {
		r.Name, r.Version, r.entry = "whisper.cpp", "1.9.6", "whisper-cli"
		r.pkg = archive{
			whisperSource,
			"7ab15dc88022d2425ad94dcffd8abbf1b6d7018089b4e48d6b40780738e0b445",
			"whisper.cpp-1.9.6",
			10064959,
		}
	} else {
		r.Name, r.Version, r.entry = "audio.cpp", "0.9.9", "audiocpp_cli"
		switch r.Profile {
		case "darwin-arm64":
			r.pkg = archive{audioBase + "audio-v0.9.9-bin-macos-arm64-metal.tar.gz", "bf02f66333e74a22cf30423e9780e4a00f6de9c61ca3236073895c3ef4098e25", "", 46786811}
			r.Profile += "-metal"
		case "darwin-amd64":
			r.pkg = archive{audioBase + "audio-v0.9.9-bin-macos-x64-cpu.tar.gz", "41bcd24b96cfc76e8e7fbe3622cbae846008826d15da76f737f89adffda185fc", "", 49718387}
		case "linux-arm64":
			r.pkg = archive{audioBase + "audio-v0.9.9-b583f2ff-bin-ubuntu-arm64-cpu-portable.tar.gz", "2cef85296b8cc5152357400adb50a09d502b7c413675816f798ee06f0da084de", "", 72176189}
		case "linux-amd64":
			r.pkg = archive{audioBase + "audio-v0.9.9-bin-ubuntu-x64-cpu-portable.tar.gz", "a5bd44b4b24f59fd2ad04f9ae9910c53ed6212cfda90ccdf045bad4fc2ad388f", "", 81688095}
			if p.Device != "cpu" && p.Device != "" {
				r.Profile += "-vulkan"
				r.pkg = archive{audioBase + "audio-v0.9.9-bin-ubuntu-x64-vulkan-portable.tar.gz", "6c01ed5f6a6a6add1d15978ed91f4e229f0f10bbaa7f4a7eb1dd98f7ad8a4564", "", 95517504}
			}
		case "windows-amd64":
			r.pkg = archive{audioBase + "audio-v0.9.9-bin-windows-x64-cpu-portable.zip", "ff5bd6f59d5ab11b765f0b1253df74da63b4edf153845d68064ddfa2decc410f", "", 42075187}
			if p.Device != "cpu" && p.Device != "" {
				r.Profile += "-vulkan"
				r.pkg = archive{audioBase + "audio-v0.9.9-bin-windows-x64-vulkan-portable.zip", "99e8a05111441e504b9c3df7a4f8c4a3d79abc3fd2c4ea14e50d09e11718295f", "", 59411087}
			}
		default:
			r.Reason = "此平台暂未发布 audio.cpp 预编译包"
		}
	}
	if p.OS == "windows" {
		r.entry += ".exe"
	}
	if id == Audio && r.Reason == "" {
		r.phonemes = speechLibrary(p.OS, p.Arch)
	}
	r.Size = r.pkg.size + r.phonemes.size
	return r
}

func mediaFile(name string) bool {
	return name == "audiocpp_cli" || name == "audiocpp_cli.exe" || name == "LICENSE" ||
		strings.HasPrefix(name, "model_specs/") ||
		name == "model_specs" ||
		strings.HasPrefix(name, "libggml") ||
		strings.HasSuffix(name, ".dll")
}
func buildWhisper(ctx context.Context, r Release, dir string, log Progress) error {
	cmake, e := exec.LookPath("cmake")
	if e != nil {
		return errors.New("编译 whisper.cpp 需要 CMake 与本机 C++ 工具链")
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, cmake, args...)
		cmd.Dir = dir
		cmd.Env = Environment()
		return hostenv.RunInstaller(cmd, func(msg string) { log("build", 0, 0, msg) })
	}
	args := []string{
		"-S",
		".",
		"-B",
		"build-bq",
		"-DCMAKE_BUILD_TYPE=Release",
		"-DBUILD_SHARED_LIBS=OFF",
		"-DWHISPER_BUILD_TESTS=OFF",
		"-DWHISPER_BUILD_EXAMPLES=ON",
		"-DGGML_NATIVE=OFF",
		"-DFETCHCONTENT_FULLY_DISCONNECTED=ON",
	}
	if r.System == "darwin" {
		args = append(args, "-DGGML_METAL=ON", "-DGGML_METAL_EMBED_LIBRARY=ON")
	}
	if e = run(args...); e != nil {
		return fmt.Errorf("初始化 whisper.cpp 失败，请检查 CMake、C++ 工具链和构建日志（%w）", e)
	}
	if e = run("--build", "build-bq", "--config", "Release", "--target", "whisper-cli", "--parallel", strconv.Itoa(min(4, runtime.NumCPU()))); e != nil {
		return fmt.Errorf("编译 whisper.cpp 失败（%w）", e)
	}
	dest := filepath.Join(dir, r.entry)
	for _, folder := range []string{"bin", "bin/Release"} {
		src := filepath.Join(dir, "build-bq", folder, r.entry)
		if executable(src) {
			if e = os.Rename(src, dest); e != nil {
				return e
			}
			break
		}
	}
	if !executable(dest) {
		return errPackage
	}
	files, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	// Only this freshly created generation is cleaned. Keep its license.
	for _, file := range files {
		if file.Name() != r.entry && !strings.HasPrefix(file.Name(), "LICENSE") {
			if e = os.RemoveAll(filepath.Join(dir, file.Name())); e != nil {
				return e
			}
		}
	}
	return nil
}
func verifyAudio(ctx context.Context, r Release, dir string, log Progress) error {
	flag := "--version"
	if r.ID == Whisper {
		flag = "--help"
	}
	cmd := exec.CommandContext(ctx, filepath.Join(dir, r.entry), flag)
	cmd.Dir = dir
	cmd.Env = Environment()
	log("verify", 0, 0, "验证音频命令行工具")
	if e := hostenv.RunInstaller(cmd, func(string) {}); e != nil {
		return fmt.Errorf("%s 自检失败（%w）", r.Name, e)
	}
	return nil
}
