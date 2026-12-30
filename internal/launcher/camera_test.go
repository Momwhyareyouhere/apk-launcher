package launcher

import "testing"

func TestCameraEnv(t *testing.T) {
	in := &Instance{App: AppInfo{Runner: RunnerRbxrt}}
	if cameraEnv(in) != nil {
		t.Error("the camera is allowed without asking")
	}
	in.Camera = true
	if e := cameraEnv(in); len(e) != 1 || e[0] != "RBXRT_CAMERA=1" {
		t.Errorf("allowed: %v", e)
	}
	in.App.Runner = "other"
	if cameraEnv(in) != nil {
		t.Error("an app that is not Roblox got the camera")
	}
}
