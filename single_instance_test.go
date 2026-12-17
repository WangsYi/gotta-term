package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestShouldEnforceSingleInstance(t *testing.T) {
	t.Setenv("GOTTA_SCENE", "")
	t.Setenv("GOTTA_DEMO", "")
	t.Setenv("GOTTA_ALLOW_MULTI", "")
	if !shouldEnforceSingleInstance() {
		t.Fatal("expected single-instance enforcement enabled by default")
	}

	for _, envKey := range []string{"GOTTA_SCENE", "GOTTA_DEMO", "GOTTA_ALLOW_MULTI"} {
		t.Run(envKey, func(t *testing.T) {
			t.Setenv(envKey, "1")
			if shouldEnforceSingleInstance() {
				t.Fatalf("expected single-instance enforcement disabled when %s is set", envKey)
			}
		})
	}
}

func TestSingleInstanceHelperProcess(t *testing.T) {
	role := os.Getenv("GOTTA_SI_ROLE")
	if role == "" {
		return
	}
	name := os.Getenv("GOTTA_SI_NAME")
	mygo.App.SetName(name)
	got := mygo.App.RequestSingleInstanceLock()
	switch role {
	case "primary":
		if !got {
			fmt.Fprintln(os.Stderr, "primary failed to acquire lock")
			os.Exit(2)
		}
		fmt.Println("LOCKED")
		// Hold lock until parent closes stdin.
		_, _ = io.ReadAll(os.Stdin)
		os.Exit(0)
	case "secondary":
		if got {
			fmt.Fprintln(os.Stderr, "secondary unexpectedly acquired lock")
			os.Exit(3)
		}
		fmt.Println("FORWARDED")
		os.Exit(0)
	default:
		os.Exit(4)
	}
}

func TestSingleInstanceLockForwardsSecondLaunch(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	uniqueName := fmt.Sprintf("gotta-si-test-%d-%d", os.Getpid(), time.Now().UnixNano())

	pCmd := exec.Command(exe, "-test.run=^TestSingleInstanceHelperProcess$")
	pCmd.Env = append(os.Environ(),
		"GOTTA_SI_ROLE=primary",
		"GOTTA_SI_NAME="+uniqueName,
	)
	pIn, err := pCmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	pOut, err := pCmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := pCmd.Start(); err != nil {
		t.Fatalf("start primary: %v", err)
	}
	defer func() {
		_ = pIn.Close()
		_ = pCmd.Wait()
	}()

	ready := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pOut)
		if sc.Scan() {
			ready <- strings.TrimSpace(sc.Text())
		} else {
			ready <- ""
		}
	}()
	select {
	case line := <-ready:
		if line != "LOCKED" {
			t.Fatalf("primary did not report LOCKED: %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for primary lock")
	}

	sCmd := exec.Command(exe, "-test.run=^TestSingleInstanceHelperProcess$")
	sCmd.Env = append(os.Environ(),
		"GOTTA_SI_ROLE=secondary",
		"GOTTA_SI_NAME="+uniqueName,
	)
	out, err := sCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("secondary launch failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "FORWARDED") {
		t.Fatalf("expected secondary output to contain FORWARDED, got: %s", out)
	}
}
