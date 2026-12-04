// Package envfile loads an explicitly selected dotenv file.
package envfile

import (
	"fmt"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

// Load reads ENV_FILE when set. The process environment takes precedence.
func Load() error {
	path := strings.TrimSpace(os.Getenv("ENV_FILE"))
	if path == "" {
		return nil
	}
	if err := godotenv.Load(path); err != nil {
		return fmt.Errorf("load ENV_FILE %q: %w", path, err)
	}
	return nil
}
