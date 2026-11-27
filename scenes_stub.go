//go:build !scenes

package main

import "gotta/internal/workspace"

// The default build compiles the WARP_GO_SCENE/WARP_GO_DEMO hooks out.
func sceneInit(*workspace.Workspace) {}
func runScenes(*workspace.Workspace) {}
