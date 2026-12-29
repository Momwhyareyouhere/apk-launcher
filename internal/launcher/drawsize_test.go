package launcher

import (
	"path/filepath"
	"testing"
)

func TestDrawSize(t *testing.T) {
	s, app := testStore(t)
	roblox := *testInfo
	info := &roblox
	info.Runner = RunnerRbxrt
	in, err := s.Create("rob", app, info)
	if err != nil {
		t.Fatal(err)
	}
	if env := finish(in, "/bin/true", nil).Env; in.DrawPercent() != 100 || containsEnv(env, "RBXRT_RENDER_SCALE=1.00") {
		t.Errorf("a new instance does not draw at full size")
	}
	if _, err := s.SetDrawSize("rob", "balanced"); err != nil {
		t.Fatal(err)
	}
	if in, err = s.Get("rob"); err != nil || in.DrawPercent() != 75 {
		t.Fatalf("the size was not kept: %v, %v", in, err)
	}
	if !containsEnv(finish(in, "/bin/true", nil).Env, "RBXRT_RENDER_SCALE=0.75") {
		t.Errorf("rbxrt is not told the size")
	}
	for _, bad := range []string{"", "75", "sharp"} {
		if _, err := s.SetDrawSize("rob", bad); err == nil {
			t.Errorf("SetDrawSize(%q) worked", bad)
		}
	}
	if in, _ = s.SetDrawSize("rob", "Default"); in == nil || drawSizeEnv(in) != nil {
		t.Errorf("back to full size failed")
	}
	other, err := s.Create("other", filepath.Clean(app), testInfo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDrawSize(other.Name, "balanced"); err == nil {
		t.Errorf("an app that is not Roblox got a drawing size")
	}
}
