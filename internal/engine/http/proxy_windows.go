package httpengine

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

// Read only the current user's manual settings. Never run PAC scripts or
// modify the user's registry/environment. Re-read on retries and redirects.
func systemProxy() (manualProxy, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return manualProxy{}, nil
	}
	if err != nil {
		return manualProxy{}, err
	}
	defer key.Close()
	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if errors.Is(err, registry.ErrNotExist) || (err == nil && enabled == 0) {
		return manualProxy{}, nil
	}
	if err != nil {
		return manualProxy{}, err
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return manualProxy{}, errProxyConfig
	}
	except, _, err := key.GetStringValue("ProxyOverride")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return manualProxy{}, err
	}
	return manualProxy{server: server, except: except}, nil
}
