//go:build !windows

package httpengine

func systemProxy() (manualProxy, error) { return manualProxy{}, nil }
