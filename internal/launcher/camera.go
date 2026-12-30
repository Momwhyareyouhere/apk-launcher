package launcher

import (
	"fmt"
	"os"

	"apk-launcher/internal/webcam"
)

// Roblox can animate the player's face from the webcam. It gets the camera only
// if the user allowed it for the instance; the default is no.

// CanCamera says whether an instance can use the webcam at all.
func CanCamera(in *Instance) bool { return in.App.Runner == RunnerRbxrt }

// SetCamera allows or forbids an instance the webcam, from its next start on.
func (s *Store) SetCamera(name string, on bool) (*Instance, error) {
	in, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	if !CanCamera(in) {
		return nil, fmt.Errorf("%s is not Roblox: only Roblox can use the camera", name)
	}
	in.Camera = on
	return in, s.Save(in)
}

// CameraProblem says why no webcam can be used right now, or "".
func CameraProblem() string {
	if len(webcam.List()) > 0 {
		return ""
	}
	if id := os.Getenv("FLATPAK_ID"); id != "" {
		return "The Flatpak may not use webcams yet. Allow it in a terminal, then restart the launcher:\n" +
			"flatpak override --user --device=all " + id
	}
	return "No webcam was found."
}

// cameraEnv tells rbxrt.
func cameraEnv(in *Instance) []string {
	if !in.Camera || !CanCamera(in) {
		return nil
	}
	return []string{"RBXRT_CAMERA=1"}
}
