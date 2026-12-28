package engines

import (
	"os"
	"path/filepath"
	"runtime"
)

// The native library and language tables ship together. Extract the pinned
// platform wheel in the generation directory, without invoking Python or
// changing any system library search path.
func speechLibrary(system, arch string) archive {
	switch system + "-" + arch {
	case "darwin-amd64":
		return archive{
			"https://files.pythonhosted.org/packages/f8/92/f44ed7f531143c3c6c97d56e2b0f9be8728dc05e18b96d46eb539230ed46/espeakng_loader-0.2.4-py3-none-macosx_10_12_x86_64.whl",
			"b77477ae2ddf62a748e04e49714eabb2f3a24f344166200b00539083bd669904",
			"",
			9938387,
		}
	case "darwin-arm64":
		return archive{
			"https://files.pythonhosted.org/packages/a8/26/258c0cd43b9bc1043301c5f61767d6a6c3b679df82790c9cb43a3277b865/espeakng_loader-0.2.4-py3-none-macosx_11_0_arm64.whl",
			"d27cdca31112226e7299d8562e889d3e38a1e48055c9ee381b45d669072ee59f",
			"",
			9892565,
		}
	case "linux-amd64":
		return archive{
			"https://files.pythonhosted.org/packages/de/1e/25ec5ab07528c0fbb215a61800a38eca05c8a99445515a02d7fa5debcb32/espeakng_loader-0.2.4-py3-none-manylinux_2_17_x86_64.manylinux2014_x86_64.whl",
			"08721baf27d13d461f6be6eed9a65277e70d68234ff484fd8b9897b222cdcb6d",
			"",
			10078484,
		}
	case "linux-arm64":
		return archive{
			"https://files.pythonhosted.org/packages/d9/ad/1b768d8daffc2996e07bbcb6f534d8de3202cd75fce1f1c45eced1ce6465/espeakng_loader-0.2.4-py3-none-manylinux_2_28_aarch64.whl",
			"d1e798141b46a050cdb75fcf3c17db969bb2c40394f3f4a48910655d547508b9",
			"",
			10037736,
		}
	case "windows-amd64":
		return archive{
			"https://files.pythonhosted.org/packages/9d/ed/a3d872fbad4f3a3f3db0e8c31768ab14e77cd77306de16b8b20b1e1df7ea/espeakng_loader-0.2.4-py3-none-win_amd64.whl",
			"41f1e08ac9deda2efd1ea9de0b81dab9f5ae3c4b24284f76533d0a7b1dd7abd7",
			"",
			9437292,
		}
	case "windows-arm64":
		return archive{
			"https://files.pythonhosted.org/packages/29/64/0b75bc50ec53b4e000bac913625511215aa96124adf5dba8c4baa17c02cd/espeakng_loader-0.2.4-py3-none-win_arm64.whl",
			"d7a2928843eaeb2df82f99a370f44e8a630f59b02f9b0d1f168a03c4eeb76b89",
			"",
			9426841,
		}

	}
	return archive{}
}
func speechLibraryDir(dir, system string) string {
	name := map[string]string{"darwin": "libespeak-ng.dylib", "linux": "libespeak-ng.so", "windows": "espeak-ng.dll"}[system]
	if name == "" {
		return ""
	}
	lib := filepath.Join(dir, "espeakng_loader")
	for _, p := range []string{filepath.Join(lib, name), filepath.Join(lib, "espeak-ng-data", "phondata")} {
		if st, e := os.Lstat(p); e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return ""
		}
	}
	return lib
}

// Only the audio process sees these overrides. A user-managed executable
// without the companion package continues to use the host phonemizer.
func AudioEnvironment(exe string) []string {
	dir := filepath.Dir(exe)
	lib := speechLibraryDir(dir, runtime.GOOS)
	env := []string{"GGML_BACKEND_PATH=" + dir}
	if lib != "" {
		env = append(env, "ESPEAK_DATA_PATH="+lib)
	}
	paths := func(key string, dirs ...string) string {
		result := ""
		for _, folder := range append(dirs, os.Getenv(key)) {
			if folder == "" {
				continue
			}
			if result != "" {
				result += string(os.PathListSeparator)
			}
			result += folder
		}
		return key + "=" + result
	}
	switch runtime.GOOS {
	case "linux":
		env = append(env, paths("LD_LIBRARY_PATH", dir, lib))
	case "darwin":
		if lib != "" {
			env = append(env, paths("DYLD_LIBRARY_PATH", lib))
		}
	case "windows":
		if lib != "" {
			env = append(env, paths("PATH", lib))
		}
	}
	return env
}
