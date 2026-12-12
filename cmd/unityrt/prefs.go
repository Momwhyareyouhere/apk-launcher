package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"apk-launcher/internal/hostabi"
)

// android.content.SharedPreferences: the app's saved settings. Unity's
// PlayerPrefs lives in one (<package>.v2.playerprefs), so a game's options,
// and often its progress, do too. As on Android, an editor's changes count
// once apply or commit is called, and then go to the disk:
// <game folder>/shared_prefs/<name>.json.

type prefValue struct {
	Type string   `json:"type"` // string, int, long, float, boolean, set
	Text string   `json:"value,omitempty"`
	Set  []string `json:"set,omitempty"`
}

type prefs struct {
	mu     sync.Mutex
	path   string
	values map[string]prefValue
}

// prefsEdit is an editor's changes that are not applied yet.
type prefsEdit struct {
	mu    sync.Mutex
	of    *prefs
	clear bool
	set   map[string]*prefValue // nil: remove
}

// openPrefs reads the preferences saved at path (none yet: empty). A file
// that cannot be read is kept aside, not overwritten.
func openPrefs(path string) *prefs {
	p := &prefs{path: path, values: map[string]prefValue{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "unityrt: saved settings: %v\n", err)
		}
		return p
	}
	if err := json.Unmarshal(data, &p.values); err != nil || p.values == nil {
		fmt.Fprintf(os.Stderr, "unityrt: saved settings %s are damaged (%v): kept as .bad, starting empty\n", path, err)
		os.Rename(path, path+".bad")
		p.values = map[string]prefValue{}
	}
	return p
}

func (p *prefs) edit() *prefsEdit { return &prefsEdit{of: p, set: map[string]*prefValue{}} }

func (e *prefsEdit) put(key string, v *prefValue) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.set[key] = v
}

// apply makes the changes count and saves them: clear first, whatever the
// order of the calls was, as Android does.
func (e *prefsEdit) apply() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.clear && len(e.set) == 0 {
		return nil
	}
	p := e.of
	p.mu.Lock()
	defer p.mu.Unlock()
	changed := e.clear && len(p.values) > 0
	if e.clear {
		p.values = map[string]prefValue{}
	}
	for k, v := range e.set {
		old, had := p.values[k]
		if v == nil {
			changed = changed || had
			delete(p.values, k)
			continue
		}
		changed = changed || !had || old.Type != v.Type || old.Text != v.Text || v.Type == "set"
		p.values[k] = *v
	}
	e.clear, e.set = false, map[string]*prefValue{}
	if !changed {
		return nil
	}
	return p.save()
}

func (p *prefs) save() error {
	data, err := json.MarshalIndent(p.values, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return err
	}
	tmp := p.path + ".part"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.path)
}

// get returns a value if the key is there with that type.
func (p *prefs) get(key, typ string) (prefValue, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.values[key]
	return v, ok && v.Type == typ
}

// bits is a number or boolean as JNI passes it (a float: its 32 bits).
func (v prefValue) bits() uintptr {
	switch v.Type {
	case "float":
		f, _ := strconv.ParseFloat(v.Text, 32)
		return uintptr(math.Float32bits(float32(f)))
	case "boolean":
		if v.Text == "true" {
			return 1
		}
		return 0
	}
	n, _ := strconv.ParseInt(v.Text, 10, 64)
	return uintptr(n)
}

// prefFromBits is the opposite of bits.
func prefFromBits(typ string, b uintptr) *prefValue {
	v := &prefValue{Type: typ}
	switch typ {
	case "float":
		v.Text = strconv.FormatFloat(float64(math.Float32frombits(uint32(b))), 'g', -1, 32)
	case "boolean":
		v.Text = strconv.FormatBool(b&0xff != 0)
	case "int":
		v.Text = strconv.FormatInt(int64(int32(b)), 10)
	default:
		v.Text = strconv.FormatInt(int64(b), 10)
	}
	return v
}

func (v prefValue) object() uintptr {
	switch v.Type {
	case "string":
		return hostabi.NewJavaString(v.Text)
	case "int":
		return hostabi.Box("java/lang/Integer", v.bits())
	case "long":
		return hostabi.Box("java/lang/Long", v.bits())
	case "float":
		return hostabi.Box("java/lang/Float", v.bits())
	case "boolean":
		return hostabi.Box("java/lang/Boolean", v.bits())
	}
	items := make([]uintptr, len(v.Set))
	for i, s := range v.Set {
		items[i] = hostabi.NewJavaString(s)
	}
	return newJavaSet(items)
}

// prefsFile is the file for preferences called name. The name is the game's
// choice: characters that could leave the folder are encoded.
func prefsFile(dir, name string) string {
	return filepath.Join(dir, "shared_prefs", "p."+url.PathEscape(name)+".json")
}

func seedPrefs(dir, pkg string) {
	const sp, ed = "android/content/SharedPreferences", "android/content/SharedPreferences$Editor"
	call := hostabi.SetFakeMethodCallFunc
	text := func(h uintptr) string { s, _ := hostabi.JavaStringValue(h); return s }

	var mu sync.Mutex
	opened := map[string]uintptr{} // name -> the one SharedPreferences object
	var objects, editors sync.Map  // object -> *prefs, *prefsEdit
	open := func(name string) uintptr {
		mu.Lock()
		defer mu.Unlock()
		if o, ok := opened[name]; ok {
			return o
		}
		o := hostabi.NewFakeObject(sp)
		objects.Store(o, openPrefs(prefsFile(dir, name)))
		opened[name] = o
		return o
	}
	for _, class := range []string{activityClass, "android/content/Context", "android/content/ContextWrapper", "android/app/Activity", "android/app/Application"} {
		call(class, "getSharedPreferences", func(_ uintptr, _ string, a [3]uintptr) uintptr { return open(text(a[0])) })
		call(class, "getPreferences", func(uintptr, string, [3]uintptr) uintptr { return open("UnityPlayerActivity") })
	}
	for _, class := range []string{"android/preference/PreferenceManager", "androidx/preference/PreferenceManager"} {
		call(class, "getDefaultSharedPreferences", func(uintptr, string, [3]uintptr) uintptr { return open(pkg + "_preferences") })
	}

	on := func(name string, f func(p *prefs, a [3]uintptr) uintptr) {
		call(sp, name, func(obj uintptr, _ string, a [3]uintptr) uintptr {
			p, ok := objects.Load(obj)
			if !ok {
				return 0
			}
			return f(p.(*prefs), a)
		})
	}
	edit := func(name string, f func(e *prefsEdit, a [3]uintptr)) {
		call(ed, name, func(obj uintptr, _ string, a [3]uintptr) uintptr {
			if e, ok := editors.Load(obj); ok {
				f(e.(*prefsEdit), a)
			}
			return obj
		})
	}
	for typ, name := range map[string]string{"int": "Int", "long": "Long", "float": "Float", "boolean": "Boolean"} {
		on("get"+name, func(p *prefs, a [3]uintptr) uintptr {
			if v, ok := p.get(text(a[0]), typ); ok {
				return v.bits()
			}
			return a[1]
		})
		edit("put"+name, func(e *prefsEdit, a [3]uintptr) { e.put(text(a[0]), prefFromBits(typ, a[1])) })
	}
	for typ, name := range map[string]string{"string": "String", "set": "StringSet"} {
		on("get"+name, func(p *prefs, a [3]uintptr) uintptr {
			if v, ok := p.get(text(a[0]), typ); ok {
				return v.object()
			}
			return a[1]
		})
	}
	edit("putString", func(e *prefsEdit, a [3]uintptr) {
		if s, ok := hostabi.JavaStringValue(a[1]); ok {
			e.put(text(a[0]), &prefValue{Type: "string", Text: s})
			return
		}
		e.put(text(a[0]), nil) // putString(key, null) removes the key
	})
	edit("putStringSet", func(e *prefsEdit, a [3]uintptr) {
		items, ok := javaSetItems(a[1])
		if !ok {
			e.put(text(a[0]), nil)
			return
		}
		v := &prefValue{Type: "set"}
		for _, o := range items {
			v.Set = append(v.Set, text(o))
		}
		e.put(text(a[0]), v)
	})
	on("contains", func(p *prefs, a [3]uintptr) uintptr {
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, ok := p.values[text(a[0])]; ok {
			return 1
		}
		return 0
	})
	on("getAll", func(p *prefs, _ [3]uintptr) uintptr {
		p.mu.Lock()
		defer p.mu.Unlock()
		m := map[string]uintptr{}
		for k, v := range p.values {
			m[k] = v.object()
		}
		return newJavaMap(m)
	})
	on("edit", func(p *prefs, _ [3]uintptr) uintptr {
		o := hostabi.NewFakeObject(ed)
		editors.Store(o, p.edit())
		return o
	})
	for _, n := range []string{"registerOnSharedPreferenceChangeListener", "unregisterOnSharedPreferenceChangeListener"} {
		on(n, func(*prefs, [3]uintptr) uintptr { return 0 })
	}
	edit("remove", func(e *prefsEdit, a [3]uintptr) { e.put(text(a[0]), nil) })
	edit("clear", func(e *prefsEdit, _ [3]uintptr) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.clear = true
	})
	for _, n := range []string{"apply", "commit"} {
		call(ed, n, func(obj uintptr, _ string, _ [3]uintptr) uintptr {
			e, ok := editors.Load(obj)
			if !ok {
				return 0
			}
			if err := e.(*prefsEdit).apply(); err != nil {
				fmt.Fprintf(os.Stderr, "unityrt: cannot save the game's settings: %v\n", err)
				return 0
			}
			return 1 // commit: saved (apply returns nothing)
		})
	}

	seedCollections()

	// android.net.Uri.encode/decode: Unity encodes PlayerPrefs texts with them
	call("android/net/Uri", "encode", func(_ uintptr, sig string, a [3]uintptr) uintptr {
		s, ok := hostabi.JavaStringValue(a[0])
		if !ok {
			return 0
		}
		allow := ""
		if strings.HasPrefix(sig, "(Ljava/lang/String;Ljava/lang/String;)") {
			allow = text(a[1])
		}
		return hostabi.NewJavaString(uriEncode(s, allow))
	})
	call("android/net/Uri", "decode", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		s, ok := hostabi.JavaStringValue(a[0])
		if !ok {
			return 0
		}
		return hostabi.NewJavaString(uriDecode(s))
	})
}

// uriEncode is Uri.encode: everything but letters, digits, _-!.~'()* and the
// allowed characters becomes %XX, byte by byte in UTF-8.
func uriEncode(s, allow string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-!.~'()*", r)) ||
			strings.ContainsRune(allow, r) {
			b.WriteRune(r)
			continue
		}
		for _, c := range []byte(string(r)) {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// uriDecode is Uri.decode: %XX become bytes, a + stays a +, and a broken
// sequence is left as a replacement character.
func uriDecode(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b = append(b, s[i])
			continue
		}
		if i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b = append(b, byte(v))
				i += 2
				continue
			}
		}
		b = append(b, "�"...)
	}
	return strings.ToValidUTF8(string(b), "�")
}

// java.util.Map, Set and Iterator, as far as reading one goes.

var javaMaps, javaSets, javaIterators sync.Map // object -> map[string]uintptr, []uintptr, *javaIterator

type javaIterator struct {
	mu    sync.Mutex
	items []uintptr
}

func newJavaMap(m map[string]uintptr) uintptr {
	o := hostabi.NewFakeObject("java/util/Map")
	javaMaps.Store(o, m)
	return o
}

func newJavaSet(items []uintptr) uintptr {
	o := hostabi.NewFakeObject("java/util/Set")
	javaSets.Store(o, items)
	return o
}

func javaSetItems(o uintptr) ([]uintptr, bool) {
	v, ok := javaSets.Load(o)
	if !ok {
		return nil, false
	}
	return v.([]uintptr), true
}

func seedCollections() {
	call := hostabi.SetFakeMethodCallFunc
	one := func(b bool) uintptr {
		if b {
			return 1
		}
		return 0
	}
	onMap := func(name string, f func(m map[string]uintptr, a [3]uintptr) uintptr) {
		call("java/util/Map", name, func(obj uintptr, _ string, a [3]uintptr) uintptr {
			m, _ := javaMaps.Load(obj)
			mm, _ := m.(map[string]uintptr)
			return f(mm, a)
		})
	}
	keys := func(m map[string]uintptr) []string {
		k := make([]string, 0, len(m))
		for s := range m {
			k = append(k, s)
		}
		sort.Strings(k)
		return k
	}
	onMap("size", func(m map[string]uintptr, _ [3]uintptr) uintptr { return uintptr(len(m)) })
	onMap("isEmpty", func(m map[string]uintptr, _ [3]uintptr) uintptr { return one(len(m) == 0) })
	onMap("get", func(m map[string]uintptr, a [3]uintptr) uintptr {
		k, _ := hostabi.JavaStringValue(a[0])
		return m[k]
	})
	onMap("containsKey", func(m map[string]uintptr, a [3]uintptr) uintptr {
		k, _ := hostabi.JavaStringValue(a[0])
		_, ok := m[k]
		return one(ok)
	})
	onMap("keySet", func(m map[string]uintptr, _ [3]uintptr) uintptr {
		var items []uintptr
		for _, k := range keys(m) {
			items = append(items, hostabi.NewJavaString(k))
		}
		return newJavaSet(items)
	})
	onMap("entrySet", func(m map[string]uintptr, _ [3]uintptr) uintptr {
		var items []uintptr
		for _, k := range keys(m) {
			e := hostabi.NewFakeObject("java/util/Map$Entry")
			hostabi.SetObjectMethodResult(e, "getKey", hostabi.NewJavaString(k))
			hostabi.SetObjectMethodResult(e, "getValue", m[k])
			items = append(items, e)
		}
		return newJavaSet(items)
	})
	call("java/util/Set", "size", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		items, _ := javaSetItems(obj)
		return uintptr(len(items))
	})
	call("java/util/Set", "isEmpty", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		items, _ := javaSetItems(obj)
		return one(len(items) == 0)
	})
	call("java/util/Set", "iterator", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		items, _ := javaSetItems(obj)
		o := hostabi.NewFakeObject("java/util/Iterator")
		javaIterators.Store(o, &javaIterator{items: items})
		return o
	})
	onIterator := func(name string, f func(it *javaIterator) uintptr) {
		call("java/util/Iterator", name, func(obj uintptr, _ string, _ [3]uintptr) uintptr {
			v, ok := javaIterators.Load(obj)
			if !ok {
				return 0
			}
			it := v.(*javaIterator)
			it.mu.Lock()
			defer it.mu.Unlock()
			return f(it)
		})
	}
	onIterator("hasNext", func(it *javaIterator) uintptr { return one(len(it.items) > 0) })
	onIterator("next", func(it *javaIterator) uintptr {
		if len(it.items) == 0 {
			return 0
		}
		o := it.items[0]
		it.items = it.items[1:]
		return o
	})
}
