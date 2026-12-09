package hostabi

import "os"

// The game window's title and its application id (which desktops use to
// group windows and pick an icon). A runner names its window with
// SetWindowName; $APK_LAUNCHER_TITLE, which apk-launcher sets to the
// instance's name, wins over that.
var windowTitle, windowAppID = "rbxrt", "rbxrt"

// SetWindowName sets the title and application id of the window opened later.
func SetWindowName(title, appID string) {
	if title != "" {
		windowTitle = title
	}
	if appID != "" {
		windowAppID = appID
	}
}

func currentWindowTitle() string {
	if t := os.Getenv("APK_LAUNCHER_TITLE"); t != "" {
		return t
	}
	return windowTitle
}
