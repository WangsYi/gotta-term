//go:build !windows

package workspace

import "os"

func readProcessMemory() (workingSetBytes, privateBytes uint64) { return 0, 0 }
func isWARPRendererLoaded() bool                                { return false }

func detectRendererMode() string {
	if os.Getenv("MYGO_GPU") == "0" {
		return "cpu"
	}
	if m, _ := getResolvedRenderer(); m != "" {
		return m
	}
	return "gpu"
}
