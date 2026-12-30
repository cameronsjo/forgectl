package history

import (
	"os"

	"github.com/cameronsjo/forgectl/internal/privdir"
)

func openHistory(path string) (*os.File, error) {
	return privdir.OpenNoBlock(path, false)
}
