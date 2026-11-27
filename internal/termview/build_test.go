package termview

import (
	"os"
	"os/exec"
)

func buildGo(dir, exe string) ([]byte, error) {
	cmd := exec.Command("go", "build", "-o", exe, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	return cmd.CombinedOutput()
}
