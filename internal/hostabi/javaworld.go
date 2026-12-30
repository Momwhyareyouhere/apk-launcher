package hostabi

import "strings"

// Java objects with identity and behaviour for runners that play the Java
// side themselves (cmd/unityrt): object arrays, boxed primitives, and
// java.lang.reflect.Method objects that JNI's FromReflectedMethod and
// ToReflectedMethod turn into method ids and back.

// NewObjectArray makes an Object[] holding elems.
func NewObjectArray(elems []uintptr) uintptr {
	h := newObjectArray(len(elems), 0)
	jniArrays.Lock()
	copy(jniArrays.objs[h], elems)
	jniArrays.Unlock()
	return h
}

// Box makes a boxed primitive (class is java/lang/Long, java/lang/Integer,
// java/lang/Boolean ...) whose xValue() getters return v.
func Box(class string, v uintptr) uintptr {
	obj := NewFakeObject(class)
	jlang.Lock()
	jlang.boxed[obj] = v
	jlang.Unlock()
	return obj
}

// SetBoxed gives a boxed object made by Box another value: for one that is
// passed again and again and read at once.
func SetBoxed(obj, v uintptr) {
	jlang.Lock()
	jlang.boxed[obj] = v
	jlang.Unlock()
}

// BoxedValue is the primitive inside a boxed object made by Box or by the
// engine (Integer.valueOf ...).
func BoxedValue(obj uintptr) (uintptr, bool) {
	jlang.Lock()
	defer jlang.Unlock()
	v, ok := jlang.boxed[obj]
	return v, ok
}

// ClassName names a class handle ("" if h is none).
func ClassName(h uintptr) string { return jniClassName(h) }

// ObjectClass names the class of a Java object handle ("" if unknown).
func ObjectClass(obj uintptr) string { return jniObjectClass(obj) }

// A reflected method: java.lang.reflect.Method for (class, name, signature).
type reflectedMethod struct {
	class, name, sig string
}

var (
	reflectedMethods = map[uintptr]reflectedMethod{} // guarded by jniObjMu
	methodObjects    = map[reflectedMethod]uintptr{} // guarded by jniObjMu
)

// NewMethod makes the java.lang.reflect.Method for a method of class.
// JNI's FromReflectedMethod turns it into the same method id GetMethodID
// gives for (class, name, sig), so the engine recognises which method it is.
//
// Asked again, it gives the same object: the engine's callbacks come with one
// up to 60 times a second.
func NewMethod(class, name, sig string) uintptr {
	key := reflectedMethod{class, name, sig}
	jniObjMu.Lock()
	obj, ok := methodObjects[key]
	jniObjMu.Unlock()
	if ok {
		return obj
	}
	obj = NewFakeObject("java/lang/reflect/Method")
	jniObjMu.Lock()
	reflectedMethods[obj] = key
	jniObjMu.Unlock()
	SetObjectMethodResult(obj, "getName", NewJavaString(name))
	SetObjectMethodResult(obj, "getDeclaringClass", jniFindClassHandle(class))
	jniObjMu.Lock()
	methodObjects[key] = obj // only now that it answers
	jniObjMu.Unlock()
	return obj
}

// MethodOf returns what a Method object stands for.
func MethodOf(obj uintptr) (class, name, sig string, ok bool) {
	jniObjMu.Lock()
	defer jniObjMu.Unlock()
	m, ok := reflectedMethods[obj]
	return m.class, m.name, m.sig, ok
}

// jniFromReflectedMethod is JNIEnv index 7: Method -> jmethodID.
func jniFromReflectedMethod(method uintptr) uintptr {
	class, name, sig, ok := MethodOf(method)
	if !ok {
		return 0
	}
	return jniMethodHandle(jniFindClassHandle(class), name, sig)
}

// jniToReflectedMethod is JNIEnv index 9: (class, jmethodID) -> Method.
func jniToReflectedMethod(cls, mid uintptr) uintptr {
	jniObjMu.Lock()
	m, ok := jniMethodIds[mid]
	jniObjMu.Unlock()
	if !ok {
		return 0
	}
	class := m.class
	if class == "" {
		class = jniClassName(cls)
	}
	return NewMethod(class, m.name, m.sig)
}

// A reflected field: java.lang.reflect.Field for (class, name, signature).
var reflectedFields = map[uintptr]reflectedMethod{} // guarded by jniObjMu

// NewField makes the java.lang.reflect.Field for a field of class; JNI's
// FromReflectedField turns it into the field id GetFieldID gives.
func NewField(class, name, sig string) uintptr {
	obj := NewFakeObject("java/lang/reflect/Field")
	jniObjMu.Lock()
	reflectedFields[obj] = reflectedMethod{class, name, sig}
	jniObjMu.Unlock()
	SetObjectMethodResult(obj, "getName", NewJavaString(name))
	SetObjectMethodResult(obj, "getDeclaringClass", jniFindClassHandle(class))
	if strings.HasPrefix(sig, "L") && strings.HasSuffix(sig, ";") {
		SetObjectMethodResult(obj, "getType", jniFindClassHandle(sig[1:len(sig)-1]))
	} else if strings.HasPrefix(sig, "[") {
		SetObjectMethodResult(obj, "getType", jniFindClassHandle(sig))
	}
	SetObjectMethodResult(obj, "getModifiers", 1) // public
	return obj
}

// FieldOf returns what a Field object stands for.
func FieldOf(obj uintptr) (class, name, sig string, ok bool) {
	jniObjMu.Lock()
	defer jniObjMu.Unlock()
	f, ok := reflectedFields[obj]
	return f.class, f.name, f.sig, ok
}

// jniFromReflectedField is JNIEnv index 8: Field -> jfieldID.
func jniFromReflectedField(field uintptr) uintptr {
	class, name, sig, ok := FieldOf(field)
	if !ok {
		return 0
	}
	return jniFieldHandle(jniFindClassHandle(class), name, sig)
}

// jniToReflectedField is JNIEnv index 12: (class, jfieldID) -> Field.
func jniToReflectedField(cls, fid uintptr) uintptr {
	jniObjMu.Lock()
	m, ok := jniFieldIds[fid]
	jniObjMu.Unlock()
	if !ok {
		return 0
	}
	class := m.class
	if class == "" {
		class = jniClassName(cls)
	}
	return NewField(class, m.name, m.sig)
}

// Classes no object can be an instance of both of (a MotionEvent is never a
// KeyEvent): IsInstanceOf answers false across them; for every other pair of
// classes it still answers true, as the runtime knows no class hierarchy.
var exclusiveClasses = map[string]bool{} // guarded by jniObjMu

// SetExclusiveClasses marks classes as mutually exclusive for IsInstanceOf.
func SetExclusiveClasses(classes ...string) {
	jniObjMu.Lock()
	defer jniObjMu.Unlock()
	for _, c := range classes {
		exclusiveClasses[c] = true
	}
}

func jniInstanceOf(obj, cls uintptr) uintptr {
	have, want := jniObjectClass(obj), jniClassName(cls)
	if have == "" || want == "" || have == want {
		return 1
	}
	jniObjMu.Lock()
	defer jniObjMu.Unlock()
	if exclusiveClasses[have] && exclusiveClasses[want] {
		return 0
	}
	return 1
}
