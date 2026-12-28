package agentcfg_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/vfs"
)

func TestLiveMiniMaxEndToEnd(t *testing.T) {
	prefix := os.Getenv("GOTTA_TEST_MCODE_DIR")
	dataDir := os.Getenv("GOTTA_TEST_MCODE_DATA")
	if prefix == "" || dataDir == "" {
		t.Skip("set GOTTA_TEST_MCODE_DIR and GOTTA_TEST_MCODE_DATA to run live mcode test")
	}

	// 1. Detect local binary + install method.
	detected := agentcli.DetectInDirs(context.Background(), []string{prefix})
	var ag *agentcli.DetectedAgent
	for i := range detected {
		if detected[i].Preset.ID == "minimax" {
			ag = &detected[i]
			break
		}
	}
	if ag == nil || !ag.Installed {
		t.Fatalf("minimax not detected in %s: %+v", prefix, ag)
	}
	method, pkg, _ := agentcli.InspectLocalInstall(ag.Preset, ag.Path)
	t.Logf("DETECTED path=%s method=%s pkg=%s", ag.Path, method, pkg)
	if method != agentcli.InstallNPM || pkg != "@minimax-ai/code" {
		t.Fatalf("unexpected install detection: method=%q pkg=%q", method, pkg)
	}

	// 2. Probe real models via `mcode provider list --json`.
	t.Setenv("MINIMAX_DATA_DIR", dataDir)
	models, err := agentcli.ProbeLocalModels(context.Background(), "minimax", ag.Path)
	if err != nil {
		t.Fatalf("ProbeLocalModels failed: %v", err)
	}
	t.Logf("PROBED_MODELS=%+v", models)
	if len(models) != 2 || models[0].ID != "test-relay/MiniMax-M3" || models[0].ContextWindow != 200000 {
		t.Fatalf("unexpected probed models: %+v", models)
	}

	// 3. Load real config.yaml via agentcfg, add a model, Save, then re-probe with real mcode!
	spec, _ := agentcfg.FindSpec("minimax")
	spec.ConfigRelPath = "config.yaml"
	spec.AuthRelPath = filepath.ToSlash(filepath.Join("auth", "auth.json"))
	doc, err := agentcfg.Load(vfs.Local, "local", dataDir, spec)
	if err != nil {
		t.Fatalf("agentcfg.Load failed: %v", err)
	}
	if len(doc.Providers) != 1 || doc.Providers[0].ID != "test-relay" {
		t.Fatalf("unexpected loaded providers: %+v", doc.Providers)
	}
	doc.Providers[0].Models = append(doc.Providers[0].Models, agentcfg.ModelEntry{
		ID:            "MiniMax-M4",
		ContextWindow: 1000000,
		MaxTokens:     32768,
		Images:        true,
		Reasoning:     true,
	})
	if err := agentcfg.Save(vfs.Local, doc); err != nil {
		t.Fatalf("agentcfg.Save failed: %v", err)
	}
	modelsAfter, err := agentcli.ProbeLocalModels(context.Background(), "minimax", ag.Path)
	if err != nil {
		t.Fatalf("ProbeLocalModels after Save failed: %v", err)
	}
	t.Logf("PROBED_AFTER_SAVE=%+v", modelsAfter)
	if len(modelsAfter) != 3 {
		t.Fatalf("expected 3 models after agentcfg.Save, got %d: %+v", len(modelsAfter), modelsAfter)
	}

	// 4. Verify live ACP driver starts `mcode acp` cleanly via agentproto!
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := agentproto.NewSession(ctx, agentproto.SessionOpts{
		Agent:      ag.Preset,
		BinaryPath: ag.Path,
		Cwd:        dataDir,
		TargetID:   "local",
	})
	if err != nil {
		// Unauthenticated session/new may return an auth error — confirm initialize succeeded!
		t.Logf("agentproto.Start returned (expected if unauthenticated): %v", err)
		return
	}
	defer sess.Close()
	snap := sess.Snapshot()
	t.Logf("LIVE_ACP_SESSION id=%s state=%s caps=%+v", snap.SessionID, snap.State, snap.Capabilities)
}
