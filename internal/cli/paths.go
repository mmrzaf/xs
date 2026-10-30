package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func defaultDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine the config directory (%v); use --dir", err)
	}
	return filepath.Join(base, "xray"), nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

// fileStem returns the file name without directory and .json extension.
func fileStem(path string) string {
	return strings.TrimSuffix(filepath.Base(path), ".json")
}
