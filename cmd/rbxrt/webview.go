package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"apk-launcher/internal/hostabi"
)

// Web pages the app shows inside itself: above all Roblox's security check
// when signing in with a password. The engine asks for them over its message
// bus, in the "WebViewProtocol", which the Java app's WebViewProtocol class
// answers with an Android web view (recovered from the APK's dex):
//
//	isAvailable (request)   -> {<available>: true}
//	openWindow {url, title, isVisible, ...}
//	mutateWindow {the same, changed}
//	closeWindow
//	handleWindowClose       published by the app when the window is gone
//	signalJavascriptCallback(text)  what the page passed to
//	        __globalRobloxAndroidBridge__.executeRoblox, unchanged
//
// Here the window is a separate program, rbxrt-web (webview/rbxrt-web.c). The
// user completes the page in it; the runtime only carries messages.

const (
	classWebView  = "Java_com_roblox_protocols_webview_WebViewProtocol_"
	classBus      = "Java_com_roblox_universalapp_messagebus_MessageBus_"
	classRawCb    = "com/roblox/universalapp/messagebus/RawCallback"
	classRawReqCb = "com/roblox/universalapp/messagebus/RequestHandlerRaw"
)

type webViews struct {
	mu      sync.Mutex
	window  *webWindow
	pending []func() // calls into the engine, made on the main thread

	cookies func() []string // "name=value" for roblox.com
	signal  func(text string)
	closed  func()
	keys    map[string]string // getUrlKey -> "url", ...
}

type webWindow struct {
	in io.WriteCloser
}

func (w *webWindow) send(cmd, text string) {
	fmt.Fprintf(w.in, "%s %s\n", cmd, base64.StdEncoding.EncodeToString([]byte(text)))
}

// webView is set up by registerWebView; its step runs on the main thread.
var webView webViews

func (v *webViews) later(f func()) {
	v.mu.Lock()
	v.pending = append(v.pending, f)
	v.mu.Unlock()
}

// step makes the calls into the engine that windows have asked for.
func (v *webViews) step() {
	v.mu.Lock()
	todo := v.pending
	v.pending = nil
	v.mu.Unlock()
	for _, f := range todo {
		f()
	}
}

// registerWebView makes the runtime the engine's web view, as the Java app
// does when its main activity starts. It runs on the main thread.
func registerWebView(exports map[string]uintptr, env uintptr, cookies func() []string) {
	v := &webView
	v.cookies = cookies
	v.keys = map[string]string{}
	webCls := hostabi.FindClassHandle("com/roblox/protocols/webview/WebViewProtocol")
	busCls := hostabi.FindClassHandle("com/roblox/universalapp/messagebus/MessageBus")
	bus := hostabi.NewFakeObject("com/roblox/universalapp/messagebus/MessageBus")
	names := []string{"getProtocolName", "getIsAvailableId", "getOpenWindowId", "getMutateWindowId",
		"getCloseWindowId", "getHandleWindowCloseId", "getAvailableKey", "getUrlKey", "getTitleKey", "getIsVisibleKey"}
	for _, n := range append(names, "initializeAndroidWebViewProtocol", "signalJavascriptCallback") {
		if exports[classWebView+n] == 0 {
			fmt.Printf("webview: this engine has no %s; its web pages will not open\n", n)
			return
		}
	}
	for _, n := range []string{"getMessageId", "doSubscribeRaw", "setRequestHandlerRaw", "publishRaw"} {
		if exports[classBus+n] == 0 {
			fmt.Printf("webview: this engine has no message bus %s; its web pages will not open\n", n)
			return
		}
	}
	for _, n := range names {
		s, _ := hostabi.JavaStringValue(uintptr(hostabi.CallGuestInt3(exports[classWebView+n], env, webCls, 0)))
		v.keys[n] = s
	}
	str := hostabi.NewJavaString
	protocol := v.keys["getProtocolName"]
	id := func(method string) string {
		s, _ := hostabi.JavaStringValue(uintptr(hostabi.CallGuestInt8(exports[classBus+"getMessageId"],
			env, busCls, str(protocol), str(v.keys[method]), 0, 0, 0, 0)))
		return s
	}

	available := hostabi.NewFakeObject(classRawReqCb)
	hostabi.SetFakeMethodCallFunc(classRawReqCb, "run", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if obj != available {
			return 0
		}
		answer, _ := json.Marshal(map[string]bool{v.keys["getAvailableKey"]: true})
		return str(string(answer))
	})
	hostabi.CallGuestInt8(exports[classBus+"setRequestHandlerRaw"], env, bus,
		str(protocol), str(v.keys["getIsAvailableId"]), available, 0, 0, 0)

	subs := []struct {
		id string
		cb uintptr
	}{}
	for method, f := range map[string]func(map[string]any){
		"getOpenWindowId": v.open, "getMutateWindowId": v.mutate, "getCloseWindowId": v.close,
	} {
		cb := busCallback(f)
		subs = append(subs, struct {
			id string
			cb uintptr
		}{id(method), cb})
	}
	for _, s := range subs {
		hostabi.CallGuestInt8(exports[classBus+"doSubscribeRaw"], env, bus, str(s.id), s.cb, 0, 0, 0, 0)
	}
	v.signal = func(text string) {
		hostabi.CallGuestInt3(exports[classWebView+"signalJavascriptCallback"], env, webCls, str(text))
	}
	closeID := id("getHandleWindowCloseId")
	v.closed = func() {
		hostabi.CallGuestInt8(exports[classBus+"publishRaw"], env, bus, str(closeID), str("{}"), 0, 0, 0, 0)
	}
	hostabi.CallGuestInt3(exports[classWebView+"initializeAndroidWebViewProtocol"], env, webCls, 0)
}

var busCallbacks sync.Map // RawCallback object -> func(map[string]any)

// busCallback makes an object the engine's message bus can deliver to. The
// engine runs f on whichever of its threads published.
func busCallback(f func(params map[string]any)) uintptr {
	hostabi.SetFakeMethodCallFunc(classRawCb, "run", func(obj uintptr, _ string, args [3]uintptr) uintptr {
		if f, ok := busCallbacks.Load(obj); ok {
			text, _ := hostabi.JavaStringValue(args[0])
			var params map[string]any
			json.Unmarshal([]byte(text), &params) // some messages have none
			f.(func(map[string]any))(params)
		}
		return 0
	})
	cb := hostabi.NewFakeObject(classRawCb)
	busCallbacks.Store(cb, f)
	return cb
}

// webProgram finds rbxrt-web: where the launcher says it is, beside this
// program, or on the PATH.
func webProgram() string {
	if p := os.Getenv("RBXRT_WEB"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "rbxrt-web")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "rbxrt-web"
}

// pageHost names an address for the log, without its path and parameters:
// those can hold the sign-in's one-time codes.
func pageHost(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return "an odd address"
}

func (v *webViews) open(params map[string]any) {
	address, _ := params[v.keys["getUrlKey"]].(string)
	if u, err := url.Parse(address); err != nil || u.Scheme != "https" {
		fmt.Printf("webview: not opening %s: not an https page\n", pageHost(address))
		v.later(v.closed)
		return
	}
	v.close(nil) // one window at a time, as on Android
	cmd := exec.Command(webProgram())
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err == nil {
		var out io.ReadCloser
		if out, err = cmd.StdoutPipe(); err == nil {
			if err = cmd.Start(); err == nil {
				w := &webWindow{in: in}
				v.mu.Lock()
				v.window = w
				v.mu.Unlock()
				go v.listen(w, cmd, out)
				fmt.Printf("webview: opening a page on %s\n", pageHost(address))
				w.send("ua", strings.TrimSpace(appUserAgent())) // WebKit refuses spaces at the end
				for _, c := range v.cookies() {
					w.send("cookie", c)
				}
				v.apply(w, params)
				w.send("open", address)
				return
			}
		}
	}
	fmt.Printf("webview: cannot open Roblox's page: %v (it needs the program rbxrt-web and WebKitGTK 4.1)\n", err)
	v.later(v.closed)
}

// apply sets a window's title and whether it is visible.
func (v *webViews) apply(w *webWindow, params map[string]any) {
	if t, ok := params[v.keys["getTitleKey"]].(string); ok {
		w.send("title", t)
	}
	if visible, ok := params[v.keys["getIsVisibleKey"]].(bool); ok {
		fmt.Printf("webview: the app sets the window visible=%v\n", visible)
		if visible {
			fmt.Fprintln(w.in, "show 1")
		} else {
			fmt.Fprintln(w.in, "show 0")
		}
	}
}

func (v *webViews) mutate(params map[string]any) {
	v.mu.Lock()
	w := v.window
	v.mu.Unlock()
	if w == nil {
		return
	}
	v.apply(w, params)
	if address, ok := params[v.keys["getUrlKey"]].(string); ok && strings.HasPrefix(address, "https://") {
		w.send("open", address)
	}
}

func (v *webViews) close(map[string]any) {
	v.mu.Lock()
	w := v.window
	v.window = nil
	v.mu.Unlock()
	if w != nil {
		fmt.Fprintln(w.in, "close")
	}
}

// listen carries a window's messages to the engine until the window is gone.
func (v *webViews) listen(w *webWindow, cmd *exec.Cmd, out io.Reader) {
	r := bufio.NewReader(out)
	for {
		line, err := r.ReadString('\n')
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "js "); ok {
			if b, err := base64.StdEncoding.DecodeString(text); err == nil {
				var m struct{ ModuleID, FunctionName string } // the rest can be secret
				json.Unmarshal(b, &m)
				fmt.Printf("webview: the page sent the app %q %q\n", m.ModuleID, m.FunctionName)
				v.later(func() { v.signal(string(b)) })
			}
		}
		if err != nil {
			break
		}
	}
	w.in.Close()
	err := cmd.Wait()
	v.mu.Lock()
	replaced := v.window != nil && v.window != w
	if !replaced {
		v.window = nil
	}
	v.mu.Unlock()
	fmt.Printf("webview: window closed (%v)\n", err)
	if !replaced { // the app has only the newer window open now
		v.later(v.closed)
	}
}
