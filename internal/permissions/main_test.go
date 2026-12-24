package permissions

import (
	"os"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/shell"
)

func TestMain(m *testing.M) {
	shell.Current = func() shell.Shell { return shell.Shell{Name: "bash", Program: "bash"} } // whose commands the tests give
	os.Exit(m.Run())
}
