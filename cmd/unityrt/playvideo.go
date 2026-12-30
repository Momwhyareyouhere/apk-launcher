package main

import (
	"os"
	"strconv"
	"strings"
	"unsafe"

	"apk-launcher/internal/hostabi"
)

// Playing a video in any il2cpp game, for testing videos without a game that
// has one: UNITYRT_PLAY_VIDEO="300:/path/clip.mp4" makes, at frame 300, a
// UnityEngine.Video.VideoPlayer with a camera over the game's and plays the file;
// its state is printed every 60 frames.

type videoTest struct {
	*inspector
	path   string
	player uintptr
}

func newVideoTest() *videoTest {
	at, path, ok := strings.Cut(os.Getenv("UNITYRT_PLAY_VIDEO"), ":")
	frame, err := strconv.Atoi(at)
	if !ok || err != nil {
		return nil
	}
	return &videoTest{inspector: &inspector{frame: frame, fn: map[string]uintptr{}, seen: map[uintptr]bool{}}, path: path}
}

func (v *videoTest) find(names ...string) []uintptr {
	out := make([]uintptr, len(names))
	count := v.cell()
	list := v.call("domain_get_assemblies", v.call("domain_get"), uintptr(unsafe.Pointer(count)))
	for i := uintptr(0); i < *count; i++ {
		image := v.call("assembly_get_image", *(*uintptr)(unsafe.Pointer(list + i*8)))
		for k, name := range names {
			dot := strings.LastIndexByte(name, '.')
			ns, cl := append([]byte(name[:dot]), 0), append([]byte(name[dot+1:]), 0)
			if c := v.call("class_from_name", image, uintptr(unsafe.Pointer(&ns[0])), uintptr(unsafe.Pointer(&cl[0]))); c != 0 {
				out[k] = c
			}
		}
	}
	return out
}

// invoke calls a method (0 with a message if the game has none of that name);
// args are objects, or pointers to values.
func (v *videoTest) invoke(class, obj uintptr, name string, args ...uintptr) uintptr {
	var m uintptr
	for c := class; c != 0 && m == 0; c = v.call("class_get_parent", c) {
		m = v.method(c, name, uintptr(len(args)))
	}
	if m == 0 {
		v.print("no method %s with %d parameters", name, len(args))
		return 0
	}
	list := make([]uintptr, len(args)+1)
	copy(list, args)
	exc := v.cell()
	r := v.call("runtime_invoke", m, obj, uintptr(unsafe.Pointer(&list[0])), uintptr(unsafe.Pointer(exc)))
	if *exc != 0 {
		v.print("%s: exception %s", name, v.className(v.classOf(*exc)))
	}
	return r
}

// native calls one of the engine's own functions behind the C# methods, which a
// game's build may have dropped: UnityEngine.Video.VideoPlayer::<name>_Injected.
func (v *videoTest) native(name string, args ...uintptr) uintptr {
	full := append([]byte("UnityEngine.Video.VideoPlayer::"+name+"_Injected"), 0)
	fn := v.call("resolve_icall", uintptr(unsafe.Pointer(&full[0])))
	self := *(*uintptr)(unsafe.Pointer(v.player + 16)) // UnityEngine.Object.m_CachedPtr
	if fn == 0 || self == 0 {
		v.print("video: no %s (player %#x)", name, self)
		return 0
	}
	var a [8]uintptr
	copy(a[1:], args)
	a[0] = self
	return uintptr(hostabi.CallGuestInt8(fn, a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7]))
}

func (v *videoTest) run(frame int) {
	if v == nil || frame < v.frame {
		return
	}
	if frame > v.frame {
		if v.player != 0 && (frame-v.frame)%60 == 0 {
			v.print("video: prepared=%d playing=%d frame=%d of %d, %dx%d", v.native("get_isPrepared")&1, v.native("get_isPlaying")&1,
				int64(v.native("get_frame")), v.native("get_frameCount"), v.native("get_width")&0xffff, v.native("get_height")&0xffff)
		}
		return
	}
	c := v.find("UnityEngine.GameObject", "UnityEngine.Camera", "UnityEngine.Video.VideoPlayer", "UnityEngine.Object")
	object, camera, video := c[0], c[1], c[2]
	if object == 0 || camera == 0 || video == 0 {
		v.print("video: this game has no UnityEngine.Video.VideoPlayer")
		return
	}
	g := v.call("object_new", object)
	v.invoke(object, g, ".ctor")
	v.invoke(c[3], 0, "DontDestroyOnLoad", g)
	p := v.invoke(object, g, "AddComponent", v.call("type_get_object", v.call("class_get_type", video)))
	if p == 0 {
		return
	}
	v.player = p
	v.native("set_renderMode", 1) // CameraNearPlane
	// a camera of its own, over the game's: some scenes have none
	cam := v.invoke(object, g, "AddComponent", v.call("type_get_object", v.call("class_get_type", camera)))
	if cam != 0 {
		full := append([]byte("UnityEngine.Camera::set_depth_Injected"), 0)
		if fn := v.call("resolve_icall", uintptr(unsafe.Pointer(&full[0]))); fn != 0 {
			hostabi.CallGuestWide(fn, []uintptr{*(*uintptr)(unsafe.Pointer(cam + 16))}, 100)
		}
		v.native("set_targetCamera", *(*uintptr)(unsafe.Pointer(cam + 16)))
	}
	v.native("set_source", 1) // Url
	v.native("set_isLooping", 1)
	path := append([]byte(v.path), 0)
	v.invoke(video, p, "set_url", v.call("string_new", uintptr(unsafe.Pointer(&path[0]))))
	v.invoke(video, p, "Play")
	v.print("video: playing %s", v.path)
}
