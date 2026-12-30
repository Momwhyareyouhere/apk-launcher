package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"github.com/godbus/dbus/v5"
)

// The desktop's own file window (KDE's, GNOME's, ...), through the desktop
// portal. It runs outside the Flatpak's sandbox, so it shows every folder and
// drive of the PC, and only the files picked in it become readable for the
// launcher. The sandbox itself stays closed: the games run in it too, and
// must not be able to read the user's files.

const (
	portalName = "org.freedesktop.portal.Desktop"
	portalPath = "/org/freedesktop/portal/desktop"
)

// portalFilter is the portal's (sa(us)): a name and its patterns.
type portalFilter struct {
	Name  string
	Rules []portalRule
}

type portalRule struct {
	Kind    uint32 // 0: a file name pattern
	Pattern string
}

// anyCase makes a pattern for names that end in ext, in small or capital
// letters (the portal's patterns are case-sensitive): ".apk" -> "*.[aA][pP][kK]".
func anyCase(ext string) string {
	var b strings.Builder
	b.WriteByte('*')
	for _, r := range ext {
		if unicode.IsLetter(r) {
			fmt.Fprintf(&b, "[%c%c]", unicode.ToLower(r), unicode.ToUpper(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func appFilter() portalFilter {
	f := portalFilter{Name: "Android apps (" + strings.Join(appExtensions, ", ") + ")"}
	for _, e := range appExtensions {
		f.Rules = append(f.Rules, portalRule{0, anyCase(e)})
	}
	return f
}

// realPath is where a picked file really is. Inside a Flatpak it arrives as
// /run/user/<id>/doc/<key>/<name>; newer portals tell the real path with it.
func realPath(p string) string {
	buf := make([]byte, 4096)
	n, err := syscall.Getxattr(p, "user.document-portal.host-path", buf)
	if err != nil || n <= 0 {
		return p
	}
	if real := strings.TrimRight(string(buf[:n]), "\x00"); filepath.IsAbs(real) {
		return real
	}
	return p
}

// systemPickApps shows the window, in folder at first, and waits for the answer: the paths of the
// files picked, none if it was cancelled. An error means that this desktop
// has no such window.
func systemPickApps(folder string) ([]string, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if len(conn.Names()) == 0 {
		return nil, errors.New("no name on the session bus")
	}

	// listen for the answer before asking, so that it cannot be missed
	var id [8]byte
	rand.Read(id[:])
	token := "apklauncher" + hex.EncodeToString(id[:])
	sender := strings.ReplaceAll(strings.TrimPrefix(conn.Names()[0], ":"), ".", "_")
	request := dbus.ObjectPath(portalPath + "/request/" + sender + "/" + token)
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)
	listen := func(p dbus.ObjectPath) error {
		return conn.AddMatchSignal(dbus.WithMatchObjectPath(p),
			dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response"))
	}
	if err := listen(request); err != nil {
		return nil, err
	}

	filter := appFilter()
	var handle dbus.ObjectPath
	err = conn.Object(portalName, portalPath).Call("org.freedesktop.portal.FileChooser.OpenFile", 0,
		"", "Add app", map[string]dbus.Variant{
			"current_folder": dbus.MakeVariant(append([]byte(folder), 0)),
			"handle_token":   dbus.MakeVariant(token),
			"accept_label":   dbus.MakeVariant("Add"),
			"multiple":       dbus.MakeVariant(true),
			"filters":        dbus.MakeVariant([]portalFilter{filter}),
			"current_filter": dbus.MakeVariant(filter),
		}).Store(&handle)
	if err != nil {
		return nil, err
	}
	if handle != request { // portals before 0.9 choose the name themselves
		if err := listen(handle); err != nil {
			return nil, err
		}
	}
	for s := range signals {
		if s.Name == "org.freedesktop.portal.Request.Response" && (s.Path == request || s.Path == handle) {
			return pickedFiles(s.Body)
		}
	}
	return nil, errors.New("the session bus closed")
}

// pickedFiles reads the portal's answer: (status, {"uris": [...]}).
func pickedFiles(body []any) ([]string, error) {
	if len(body) != 2 {
		return nil, errors.New("the file window gave an unknown answer")
	}
	status, _ := body[0].(uint32)
	if status == 1 {
		return nil, nil // cancelled
	}
	results, _ := body[1].(map[string]dbus.Variant)
	uris, ok := results["uris"].Value().([]string)
	if status != 0 || !ok {
		return nil, errors.New("the file window closed without an answer")
	}
	var paths []string
	for _, u := range uris {
		p, err := url.Parse(u) // keeps a "+" in a name, unlike QueryUnescape
		if err != nil {
			return nil, err
		}
		if p.Scheme != "file" {
			return nil, fmt.Errorf("%s is not a file on this PC", u)
		}
		paths = append(paths, p.Path)
	}
	return paths, nil
}
