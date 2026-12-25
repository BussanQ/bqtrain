//go:build !darwin

package native

func safeSplashInstall(string, string) bool { return false }
