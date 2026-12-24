package gitenv_test

import (
	"os"
	"testing"

	"github.com/cameronsjo/forgectl/internal/gitenv/gitenvtest"
)

// TestMain keeps the developer's git configuration out of this package's
// repositories.
func TestMain(m *testing.M) { os.Exit(gitenvtest.Main(m)) }
