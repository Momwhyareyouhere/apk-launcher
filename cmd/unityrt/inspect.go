package main

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unsafe"

	"apk-launcher/internal/hostabi"
	"apk-launcher/internal/loader"
)

// Looking into a running il2cpp game, for finding out why it waits:
// UNITYRT_INSPECT="1700:LevelSelect|EnterLevel" prints, at frame 1700, the
// classes whose full name matches (fields, methods) and the live components of
// those classes with their values, following references UNITYRT_INSPECT_DEPTH
// (default 2) deep; -1 prints the classes alone, all of them. It only reads; it uses libil2cpp.so's exported functions.

// true: done, false: the game's code is not loaded yet
var traceCalls func() bool // UNITYRT_TRACE_CALLS, in the ARM64 mode (tracecalls.go)

type inspector struct {
	frame  int
	re     *regexp.Regexp
	depth  int
	fn     map[string]uintptr
	seen   map[uintptr]bool
	images map[uintptr]bool // the modules of the game, once run has listed them
	lines  int
	cells  []*uintptr
}

const inspectMaxLines = 6000

func newInspector() *inspector {
	at, pattern, ok := strings.Cut(os.Getenv("UNITYRT_INSPECT"), ":")
	if !ok {
		return nil
	}
	frame, err := strconv.Atoi(at)
	re, err2 := regexp.Compile(pattern)
	if err != nil || err2 != nil {
		fmt.Fprintln(os.Stderr, "unityrt: UNITYRT_INSPECT is <frame>:<regular expression>")
		return nil
	}
	in := &inspector{frame: frame, re: re, depth: 2, fn: map[string]uintptr{}, seen: map[uintptr]bool{}, images: map[uintptr]bool{}}
	if d, err := strconv.Atoi(os.Getenv("UNITYRT_INSPECT_DEPTH")); err == nil {
		in.depth = d
	}
	return in
}

// exported finds a function some loaded library exports (0 if none does).
func exported(name string) uintptr {
	for _, im := range loader.Images() {
		if a, ok := im.Exports[name]; ok {
			return a
		}
	}
	if emulatorSymbol != nil {
		return emulatorSymbol(name)
	}
	return 0
}

// emulatorSymbol finds a function of the game's in the ARM64 mode (arm64.go).
var emulatorSymbol func(name string) uintptr

// cell is a word for the game to write to. On the heap: a Go stack can move
// during a call, which the game would not know.
func (in *inspector) cell() *uintptr {
	p := new(uintptr)
	in.cells = append(in.cells, p)
	return p
}

// call calls il2cpp_<name>.
func (in *inspector) call(name string, args ...uintptr) uintptr {
	fn, ok := in.fn[name]
	if !ok {
		fn = exported("il2cpp_" + name)
		in.fn[name] = fn
	}
	if fn == 0 {
		return 0
	}
	var a [8]uintptr
	copy(a[:], args)
	return uintptr(hostabi.CallGuestInt8(fn, a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7]))
}

func (in *inspector) print(format string, args ...any) {
	if in.lines++; in.lines <= inspectMaxLines || in.depth < 0 {
		fmt.Fprintf(os.Stderr, "inspect: "+format+"\n", args...)
	}
}

func cText(p uintptr) string {
	if p == 0 {
		return ""
	}
	n := 0
	for n < 4096 && *(*byte)(unsafe.Pointer(p + uintptr(n))) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(unsafe.Pointer(p)), n))
}

func (in *inspector) className(c uintptr) string {
	name := cText(in.call("class_get_name", c))
	if d := in.call("class_get_declaring_type", c); d != 0 {
		return in.className(d) + "." + name
	}
	if ns := cText(in.call("class_get_namespace", c)); ns != "" {
		return ns + "." + name
	}
	return name
}

func (in *inspector) typeName(t uintptr) string { return cText(in.call("type_get_name", t)) }

func (in *inspector) run(frame int) {
	if in == nil || frame != in.frame {
		return
	}
	if in.call("domain_get") == 0 {
		fmt.Fprintln(os.Stderr, "unityrt: inspect: no il2cpp in this game")
		return
	}
	var classes []uintptr
	var find uintptr // UnityEngine.Resources.FindObjectsOfTypeAll(Type)
	count := in.cell()
	list := in.call("domain_get_assemblies", in.call("domain_get"), uintptr(unsafe.Pointer(count)))
	for i := uintptr(0); i < *count; i++ {
		image := in.call("assembly_get_image", *(*uintptr)(unsafe.Pointer(list + i*8)))
		in.images[image] = true
		n := in.call("image_get_class_count", image)
		for k := uintptr(0); k < n&0xffffffff; k++ {
			c := in.call("image_get_class", image, k)
			name := in.className(c)
			if name == "UnityEngine.Resources" {
				find = in.method(c, "FindObjectsOfTypeAll", 1)
			}
			if in.re.MatchString(name) {
				classes = append(classes, c)
			}
		}
	}
	heap := os.Getenv("UNITYRT_INSPECT_HEAP") != ""
	if !heap {
		for _, c := range classes {
			in.describe(c)
		}
	}
	in.literals(os.Getenv("UNITYRT_INSPECT_TEXT"))
	if in.depth < 0 { // only the declarations, for mapping a whole game
		in.print("done, %d lines", in.lines)
		return
	}
	if heap {
		in.heap(classes)
	}
	for _, c := range classes {
		if in.call("class_is_interface", c)&0xff != 0 || in.call("class_is_generic", c)&0xff != 0 || !in.isUnityObject(c) || find == 0 {
			continue
		}
		typ := in.call("type_get_object", in.call("class_get_type", c))
		args, exc := in.cell(), in.cell()
		*args = typ
		arr := in.call("runtime_invoke", find, 0, uintptr(unsafe.Pointer(args)), uintptr(unsafe.Pointer(exc)))
		if arr == 0 || *exc != 0 {
			continue
		}
		n := in.call("array_length", arr) & 0xffffffff
		in.print("LIVE %s: %d", in.className(c), n)
		for i := uintptr(0); i < n; i++ {
			o := *(*uintptr)(unsafe.Pointer(arr + 32 + i*8))
			if path := os.Getenv("UNITYRT_INSPECT_PATH"); path != "" {
				o = in.follow(o, strings.Split(path, "/"))
			}
			in.object(o, in.depth, "  ")
		}
	}
	in.print("done, %d lines", in.lines)
}

// heap finds objects of these classes that are no Unity components
// (UNITYRT_INSPECT_HEAP=1), by their first word, the class, in the process's
// writable memory: also ones no longer used. Waiting async methods are here,
// as <Method>d__N with the number of the await in <>1__state.
func (in *inspector) heap(classes []uintptr) {
	want := map[uintptr]bool{}
	for _, c := range classes {
		if !in.isUnityObject(c) {
			want[c] = true
		}
	}
	maps, _ := os.ReadFile("/proc/self/maps")
	mem, err := os.Open("/proc/self/mem")
	if err != nil {
		return
	}
	defer mem.Close()
	var found []uintptr
	buf := make([]byte, 1<<20)
	for _, line := range strings.Split(string(maps), "\n") {
		f := strings.Fields(line)
		if len(f) != 5 || !strings.HasPrefix(f[1], "rw-p") { // 5 fields: no file
			continue
		}
		lo, hi, _ := strings.Cut(f[0], "-")
		a, _ := strconv.ParseUint(lo, 16, 64)
		end, _ := strconv.ParseUint(hi, 16, 64)
		for ; a < end; a += uint64(len(buf)) {
			n, _ := mem.ReadAt(buf[:min(uint64(len(buf)), end-a)], int64(a))
			for i := 0; i+16 <= n; i += 16 {
				if want[*(*uintptr)(unsafe.Pointer(&buf[i]))] && *(*uintptr)(unsafe.Pointer(&buf[i+8])) == 0 {
					found = append(found, uintptr(a)+uintptr(i))
				}
			}
		}
	}
	in.print("HEAP: %d objects", len(found))
	for _, o := range found {
		in.object(o, in.depth, "  ")
	}
}

// literals prints the text constants at these offsets from il2cpp_init
// ("+0x1234,..."), where the game's code loads them from.
func (in *inspector) literals(spec string) {
	for _, f := range strings.Split(spec, ",") {
		off, err := strconv.ParseInt(f, 0, 64)
		if err != nil {
			continue
		}
		o := *(*uintptr)(unsafe.Pointer(exported("il2cpp_init") + uintptr(off)))
		if o&1 != 0 || o == 0 {
			in.print("TEXT %s: not loaded yet", f)
			continue
		}
		in.print("TEXT %s = %q", f, in.text(o))
	}
}

// follow walks from o through the named fields (UNITYRT_INSPECT_PATH=a/b/c).
func (in *inspector) follow(o uintptr, path []string) uintptr {
	for _, name := range path {
		next := uintptr(0)
		for c := in.classOf(o); c != 0 && next == 0; c = in.call("class_get_parent", c) {
			it := in.cell()
			for f := in.call("class_get_fields", c, uintptr(unsafe.Pointer(it))); f != 0; f = in.call("class_get_fields", c, uintptr(unsafe.Pointer(it))) {
				if strings.Contains(cText(in.call("field_get_name", f)), name) {
					next = *(*uintptr)(unsafe.Pointer(o + in.call("field_get_offset", f)))
					break
				}
			}
		}
		o = next
	}
	return o
}

func (in *inspector) classOf(o uintptr) uintptr {
	if o == 0 {
		return 0
	}
	return in.call("object_get_class", o)
}

func (in *inspector) method(c uintptr, name string, argc uintptr) uintptr {
	it := in.cell()
	for m := in.call("class_get_methods", c, uintptr(unsafe.Pointer(it))); m != 0; m = in.call("class_get_methods", c, uintptr(unsafe.Pointer(it))) {
		if cText(in.call("method_get_name", m)) == name && in.call("method_get_param_count", m)&0xff == argc && in.call("method_is_generic", m)&0xff == 0 {
			return m
		}
	}
	return 0
}

func (in *inspector) isUnityObject(c uintptr) bool {
	for ; c != 0; c = in.call("class_get_parent", c) {
		if in.className(c) == "UnityEngine.Object" {
			return true
		}
	}
	return false
}

// describe prints a class's declaration.
func (in *inspector) describe(c uintptr) {
	parent := ""
	if p := in.call("class_get_parent", c); p != 0 {
		parent = " : " + in.className(p)
	}
	in.print("CLASS %s%s", in.className(c), parent)
	it := in.cell()
	for f := in.call("class_get_fields", c, uintptr(unsafe.Pointer(it))); f != 0; f = in.call("class_get_fields", c, uintptr(unsafe.Pointer(it))) {
		static := ""
		if in.call("field_get_flags", f)&0x10 != 0 {
			static = "static "
		}
		in.print("    %s%s %s @%#x", static, in.typeName(in.call("field_get_type", f)), cText(in.call("field_get_name", f)), in.call("field_get_offset", f))
	}
	*it = 0
	base := exported("il2cpp_init")
	for m := in.call("class_get_methods", c, uintptr(unsafe.Pointer(it))); m != 0; m = in.call("class_get_methods", c, uintptr(unsafe.Pointer(it))) {
		var params []string
		for i := uintptr(0); i < in.call("method_get_param_count", m)&0xff; i++ {
			params = append(params, in.typeName(in.call("method_get_param", m, i)))
		}
		in.print("    %s %s(%s) il2cpp_init%+#x", in.typeName(in.call("method_get_return_type", m)), cText(in.call("method_get_name", m)),
			strings.Join(params, ", "), int64(*(*uintptr)(unsafe.Pointer(m))-base))
	}
}

// object prints an object's fields, its parents' included.
func (in *inspector) object(o uintptr, depth int, indent string) {
	if o == 0 || in.lines > inspectMaxLines {
		return
	}
	c := in.call("object_get_class", o)
	if in.seen[o] {
		in.print("%s(%s %#x, shown before)", indent, in.className(c), o)
		return
	}
	in.seen[o] = true
	in.print("%s%s %#x", indent, in.className(c), o)
	in.fields(c, o, depth, indent+"  ")
}

func (in *inspector) fields(c, o uintptr, depth int, indent string) {
	for ; c != 0; c = in.call("class_get_parent", c) {
		if n := in.className(c); strings.HasPrefix(n, "UnityEngine.") || n == "System.Object" || n == "System.ValueType" {
			return
		}
		it := in.cell()
		for f := in.call("class_get_fields", c, uintptr(unsafe.Pointer(it))); f != 0; f = in.call("class_get_fields", c, uintptr(unsafe.Pointer(it))) {
			if in.call("field_get_flags", f)&0x10 != 0 { // static
				continue
			}
			in.value(in.call("field_get_type", f), o+in.call("field_get_offset", f), cText(in.call("field_get_name", f)), depth, indent)
		}
	}
}

// value prints the value of type t stored at p.
func (in *inspector) value(t, p uintptr, name string, depth int, indent string) {
	tn := in.typeName(t)
	show := func(v any) { in.print("%s%s = %v (%s)", indent, name, v, tn) }
	switch kind := in.call("type_get_type", t) & 0xff; kind { // Il2CppTypeEnum
	case 0x02:
		show(*(*byte)(unsafe.Pointer(p)) != 0)
	case 0x03:
		show(strconv.QuoteRune(rune(*(*uint16)(unsafe.Pointer(p)))))
	case 0x04:
		show(*(*int8)(unsafe.Pointer(p)))
	case 0x05:
		show(*(*uint8)(unsafe.Pointer(p)))
	case 0x06:
		show(*(*int16)(unsafe.Pointer(p)))
	case 0x07:
		show(*(*uint16)(unsafe.Pointer(p)))
	case 0x08:
		show(*(*int32)(unsafe.Pointer(p)))
	case 0x09:
		show(*(*uint32)(unsafe.Pointer(p)))
	case 0x0a:
		show(*(*int64)(unsafe.Pointer(p)))
	case 0x0b:
		show(*(*uint64)(unsafe.Pointer(p)))
	case 0x0c:
		show(*(*float32)(unsafe.Pointer(p)))
	case 0x0d:
		show(*(*float64)(unsafe.Pointer(p)))
	case 0x0e, 0x12, 0x14, 0x15, 0x1c, 0x1d, 0x11: // string, class, array, generic, object, vector, struct
		c := in.call("class_from_il2cpp_type", t)
		if in.call("class_is_enum", c)&0xff != 0 {
			show(*(*int32)(unsafe.Pointer(p)))
			return
		}
		if in.call("class_is_valuetype", c)&0xff != 0 {
			in.print("%s%s: %s", indent, name, tn)
			if depth > 0 && !strings.HasPrefix(tn, "UnityEngine.") {
				in.fields(c, p-16, depth-1, indent+"  ") // offsets count the object header
			}
			return
		}
		o := *(*uintptr)(unsafe.Pointer(p))
		switch {
		case o == 0:
			show("null")
		case !in.alive(o):
			show("no object any more")
		case kind == 0x0e:
			show(strconv.Quote(in.text(o)))
		case kind == 0x1d || kind == 0x14:
			n := in.call("array_length", o) & 0xffffffff
			in.print("%s%s = %d items (%s)", indent, name, n, tn)
			in.items(o, n, depth, indent+"  ")
		case depth == 0:
			show(in.className(in.call("object_get_class", o)))
		default:
			in.print("%s%s = (%s)", indent, name, tn)
			if in.className(in.call("object_get_class", o)) == "System.String" {
				in.print("%s  %q", indent, in.text(o))
				return
			}
			in.object(o, depth-1, indent+"  ")
		}
	default:
		show(fmt.Sprintf("kind %#x", kind))
	}
}

func (in *inspector) items(arr, n uintptr, depth int, indent string) {
	ec := in.call("class_get_element_class", in.call("object_get_class", arr))
	size := in.call("array_element_size", in.call("object_get_class", arr)) & 0xffffffff
	if depth == 0 || size == 0 {
		return
	}
	for i := uintptr(0); i < n && i < 40; i++ {
		in.value(in.call("class_get_type", ec), arr+32+i*size, fmt.Sprintf("[%d]", i), depth-1, indent)
	}
}

// alive says whether o can be an object: the fields of one that is no longer
// used, which heap finds too, can point anywhere.
func (in *inspector) alive(o uintptr) bool {
	var head, class [16]byte
	return o&7 == 0 && readSelf(o, head[:]) && readSelf(*(*uintptr)(unsafe.Pointer(&head)), class[:]) &&
		in.images[*(*uintptr)(unsafe.Pointer(&class))] // a class starts with its module
}

// readSelf copies memory of this process; false if there is none at p.
func readSelf(p uintptr, to []byte) bool {
	mem, err := os.Open("/proc/self/mem")
	if err != nil || int64(p) <= 0 {
		return false
	}
	defer mem.Close()
	n, _ := mem.ReadAt(to, int64(p))
	return n == len(to)
}

// text reads a System.String.
func (in *inspector) text(s uintptr) string {
	n := int(in.call("string_length", s) & 0xffffffff)
	if n > 0 && !readSelf(in.call("string_chars", s), make([]byte, 2*min(n, 2000))) {
		return "(no text any more)"
	}
	u := unsafe.Slice((*uint16)(unsafe.Pointer(in.call("string_chars", s))), min(n, 2000))
	r := make([]rune, len(u))
	for i, c := range u {
		r[i] = rune(c)
	}
	return string(r)
}
