package launcher

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"os"
	"path"
	"sort"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"apk-launcher/internal/apk"
)

// The app's name and icon, as a phone's home screen shows them: the
// application's android:label and android:icon, looked up in resources.arsc.

// iconSize is the size of the icon.png kept in an instance.
const iconSize = 128

type part struct {
	name string
	zr   *zip.Reader
}

// readAny reads a file from whichever part has it (a bundle keeps the
// icons of each screen density in its own split).
func readAny(parts []part, name string) []byte {
	for _, p := range parts {
		if b, err := readEntry(p.zr, name); err == nil {
			return b
		}
	}
	return nil
}

// appIdentity gives the app's label and icon; either may be missing.
func appIdentity(parts []part, m *apk.Manifest) (string, image.Image) {
	var labelAttr, iconAttr, roundAttr *apk.ManifestAttr
	for _, e := range m.Elements {
		if e.Name != "application" {
			continue
		}
		for i := range e.Attrs {
			a := &e.Attrs[i]
			switch {
			case a.Name == "label" || a.ResID == 0x01010001:
				labelAttr = a
			case a.Name == "icon" || a.ResID == 0x01010002:
				iconAttr = a
			case a.Name == "roundIcon" || a.ResID == 0x0101052c:
				roundAttr = a
			}
		}
		break
	}
	var table *apk.ResTable
	if raw := readAny(parts[:1], "resources.arsc"); raw != nil {
		table, _ = apk.ParseResTable(raw)
	}

	label := ""
	if labelAttr != nil {
		if labelAttr.Type == apk.TypeString {
			label = labelAttr.Value
		} else if labelAttr.Type == apk.TypeReference && table != nil {
			label = table.String(labelAttr.Data)
		}
	}
	label = strings.TrimSpace(label)

	var icon image.Image
	if table != nil {
		for _, a := range []*apk.ManifestAttr{iconAttr, roundAttr} {
			if a != nil && a.Type == apk.TypeReference {
				if icon = drawable(parts, table, a.Data, 0); icon != nil {
					break
				}
			}
		}
	}
	if icon != nil {
		icon = scale(icon, iconSize)
	}
	return label, icon
}

// densityRank orders configurations: the sharpest bitmap first.
func densityRank(d uint16) int {
	switch d {
	case 0:
		return 160
	case 0xfffe, 0xffff:
		return -1
	}
	return int(d)
}

// drawable renders a drawable resource: a bitmap (png, webp, jpeg), a color,
// or an adaptive icon made of those. Vector drawables are not drawn.
func drawable(parts []part, t *apk.ResTable, id uint32, depth int) image.Image {
	if depth > 6 {
		return nil
	}
	vals := append([]apk.ResValue(nil), t.Lookup(id)...)
	sort.SliceStable(vals, func(i, j int) bool { return densityRank(vals[i].Density) > densityRank(vals[j].Density) })
	// bitmaps first, the sharpest first; then the rest (xml, colors, links)
	for _, v := range vals {
		if v.Type != apk.TypeString {
			continue
		}
		switch strings.ToLower(path.Ext(v.String)) {
		case ".png", ".webp", ".jpg", ".jpeg":
			if b := readAny(parts, v.String); b != nil {
				if img, _, err := image.Decode(bytes.NewReader(b)); err == nil {
					return img
				}
			}
		}
	}
	for _, v := range vals {
		switch {
		case v.Type == apk.TypeString && strings.HasSuffix(v.String, ".xml"):
			if img := adaptiveIcon(parts, t, v.String, depth); img != nil {
				return img
			}
		case v.Type == apk.TypeReference:
			if img := drawable(parts, t, v.Data, depth+1); img != nil {
				return img
			}
		case v.Type >= apk.TypeFirstColor && v.Type <= apk.TypeLastColor:
			return image.NewUniform(argb(v.Data))
		}
	}
	return nil
}

func argb(c uint32) color.NRGBA {
	return color.NRGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: uint8(c >> 24)}
}

// adaptiveIcon draws an <adaptive-icon> (Android 8+): a background and a
// foreground layer of 108dp, of which a launcher shows the middle 72dp.
func adaptiveIcon(parts []part, t *apk.ResTable, file string, depth int) image.Image {
	raw := readAny(parts, file)
	if raw == nil {
		return nil
	}
	x, err := apk.ParseManifest(raw)
	if err != nil || len(x.Elements) == 0 || x.Elements[0].Name != "adaptive-icon" {
		return nil
	}
	layer := func(name string) image.Image {
		for _, e := range x.Elements {
			if e.Name != name {
				continue
			}
			for _, a := range e.Attrs {
				if a.Name != "drawable" && a.ResID != 0x01010199 {
					continue
				}
				switch {
				case a.Type == apk.TypeReference:
					return drawable(parts, t, a.Data, depth+1)
				case a.Type >= apk.TypeFirstColor && a.Type <= apk.TypeLastColor:
					return image.NewUniform(argb(a.Data))
				}
			}
		}
		return nil
	}
	bg, fg := layer("background"), layer("foreground")
	if fg == nil {
		return nil // a vector foreground: the badge is better than a bare background
	}
	const full = 3 * iconSize / 2 // the 108dp layer; the visible 72dp is iconSize
	out := image.NewNRGBA(image.Rect(0, 0, iconSize, iconSize))
	at := image.Rect(-(full-iconSize)/2, -(full-iconSize)/2, iconSize+(full-iconSize)/2, iconSize+(full-iconSize)/2)
	for _, l := range []image.Image{bg, fg} {
		if l == nil {
			continue
		}
		if u, ok := l.(*image.Uniform); ok {
			draw.Draw(out, out.Bounds(), u, image.Point{}, draw.Over)
			continue
		}
		draw.CatmullRom.Scale(out, at, l, l.Bounds(), draw.Over, nil)
	}
	roundCorners(out, iconSize/5)
	return out
}

// roundCorners makes the corners outside a rounded square transparent.
func roundCorners(img *image.NRGBA, r int) {
	n := img.Bounds().Dx()
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			cx, cy := x, y
			if cx > n-1-r {
				cx = n - 1 - cx
			}
			if cy > n-1-r {
				cy = n - 1 - cy
			}
			if cx >= r || cy >= r {
				continue
			}
			dx, dy := r-cx, r-cy
			if dx*dx+dy*dy > r*r {
				img.SetNRGBA(x, y, color.NRGBA{})
			}
		}
	}
}

// scale fits img into a size×size square, keeping its shape.
func scale(img image.Image, size int) image.Image {
	if _, ok := img.(*image.Uniform); ok {
		return nil // a bare color is no icon
	}
	b := img.Bounds()
	if b.Dx() == size && b.Dy() == size {
		return img
	}
	w, h := size, size
	if b.Dx() > b.Dy() {
		h = size * b.Dy() / b.Dx()
	} else if b.Dy() > b.Dx() {
		w = size * b.Dx() / b.Dy()
	}
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	at := image.Rect((size-w)/2, (size-h)/2, (size-w)/2+w, (size-h)/2+h)
	draw.CatmullRom.Scale(out, at, img, b, draw.Over, nil)
	return out
}

// writeIcon saves an icon as PNG.
func writeIcon(img image.Image, p string) error {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
