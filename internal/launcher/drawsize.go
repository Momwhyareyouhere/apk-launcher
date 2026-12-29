package launcher

import (
	"fmt"
	"strings"
)

// Roblox can draw smaller than its window; the desktop stretches the picture.
// On a PC with a slow graphics chip that is less sharp but smoother.

// DrawSize is one of the sizes to choose from.
type DrawSize struct {
	Name    string
	Percent int
}

// DrawSizes are the sizes the launcher offers, the default first.
var DrawSizes = []DrawSize{{"Default", 100}, {"Balanced", 75}}

// CanDrawSize says whether an instance's drawing size can be set.
func CanDrawSize(in *Instance) bool { return in.App.Runner == RunnerRbxrt }

// DrawPercent is the size an instance draws at, in percent of its window.
func (in *Instance) DrawPercent() int {
	if in.DrawSize == 0 {
		return 100
	}
	return in.DrawSize
}

// SetDrawSize sets the size an instance draws at, one of DrawSizes by name, from
// its next start on.
func (s *Store) SetDrawSize(name, size string) (*Instance, error) {
	in, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	if !CanDrawSize(in) {
		return nil, fmt.Errorf("%s is not Roblox: only Roblox can draw at another size", name)
	}
	for _, d := range DrawSizes {
		if strings.EqualFold(d.Name, size) {
			in.DrawSize = d.Percent % 100 // full size is 0
			return in, s.Save(in)
		}
	}
	return nil, fmt.Errorf("the picture can be default or balanced, not %q", size)
}

// drawSizeEnv tells rbxrt the size.
func drawSizeEnv(in *Instance) []string {
	if in.DrawSize == 0 || !CanDrawSize(in) {
		return nil
	}
	return []string{fmt.Sprintf("RBXRT_RENDER_SCALE=%.2f", float64(in.DrawSize)/100)}
}
