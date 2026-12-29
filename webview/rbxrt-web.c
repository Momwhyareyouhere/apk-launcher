// rbxrt-web: the web view rbxrt opens for Roblox's own pages (the security
// check when signing in with a password, and others). rbxrt starts one per
// window and talks to it over its standard input and output, a line each:
//
//	in:  ua <base64>      user agent (before open)
//	     title <base64>
//	     cookie <base64>  "name=value", for roblox.com
//	     show 0|1
//	     open <base64>    address to load
//	     close
//	out: js <base64>      a message the page sent to the app
//	     closed           the window is gone (also: end of output)
//
// The page finds the object Android's web view gives it,
// __globalRobloxAndroidBridge__.executeRoblox(text). Only pages on roblox.com
// get it. Nothing is kept on disk.
#include <gtk/gtk.h>
#include <string.h>
#include <webkit2/webkit2.h>

static GtkWidget *window;
static WebKitWebView *view;
static WebKitWebContext *context;
static gboolean shown = TRUE;

// How long a page may keep its window hidden. Roblox's security check starts
// hidden and is shown when the page says it is ready; if it never does, the
// user would be left with an empty screen.
enum { HIDDEN_SECONDS = 8 };

static gboolean isRoblox(const char *uri) {
	GUri *u = uri ? g_uri_parse(uri, G_URI_FLAGS_NONE, NULL) : NULL;
	if (!u) return FALSE;
	const char *host = g_uri_get_host(u), *scheme = g_uri_get_scheme(u);
	gboolean ok = host && !g_strcmp0(scheme, "https") &&
		(!g_ascii_strcasecmp(host, "roblox.com") ||
		 (strlen(host) > 11 && !g_ascii_strcasecmp(host + strlen(host) - 11, ".roblox.com")));
	g_uri_unref(u);
	return ok;
}

static void onMessage(WebKitUserContentManager *m, WebKitJavascriptResult *r, gpointer d) {
	(void)m; (void)d;
	if (!isRoblox(webkit_web_view_get_uri(view))) return;
	char *text = jsc_value_to_string(webkit_javascript_result_get_js_value(r));
	char *b64 = g_base64_encode((guchar *)text, strlen(text));
	printf("js %s\n", b64);
	fflush(stdout);
	g_free(b64);
	g_free(text);
}

static void show(void) {
	shown = TRUE;
	gtk_widget_show_all(window);
	gtk_window_present(GTK_WINDOW(window));
}

static gboolean onHiddenLong(gpointer d) {
	(void)d;
	if (!shown) {
		fprintf(stderr, "rbxrt-web: the page did not ask to be shown; showing it\n");
		show();
	}
	return FALSE;
}

// Addresses are not logged: they can hold one-time codes.
static void onLoad(WebKitWebView *v, WebKitLoadEvent e, gpointer d) {
	(void)v; (void)d;
	if (e == WEBKIT_LOAD_FINISHED) fprintf(stderr, "rbxrt-web: page loaded\n");
}

static gboolean onLoadFailed(WebKitWebView *v, WebKitLoadEvent e, char *uri, GError *err, gpointer d) {
	(void)v; (void)e; (void)uri; (void)d;
	fprintf(stderr, "rbxrt-web: page failed to load (%s %d)\n", g_quark_to_string(err->domain), err->code);
	return FALSE;
}

// A page's request for a new window opens in this one.
static GtkWidget *onCreate(WebKitWebView *v, WebKitNavigationAction *a, gpointer d) {
	(void)d;
	webkit_web_view_load_request(v, webkit_navigation_action_get_request(a));
	return NULL;
}

// Only web pages: no files, no other programs' addresses.
static gboolean onPolicy(WebKitWebView *v, WebKitPolicyDecision *p, WebKitPolicyDecisionType t, gpointer d) {
	(void)v; (void)d;
	if (t != WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION) return FALSE;
	WebKitNavigationAction *a =
		webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(p));
	const char *uri = webkit_uri_request_get_uri(webkit_navigation_action_get_request(a));
	if (g_str_has_prefix(uri, "https:") || g_str_has_prefix(uri, "http:") ||
	    g_str_has_prefix(uri, "about:") || g_str_has_prefix(uri, "blob:") || g_str_has_prefix(uri, "data:"))
		return FALSE;
	webkit_policy_decision_ignore(p);
	return TRUE;
}

static void addCookie(const char *pair) {
	const char *eq = strchr(pair, '=');
	if (!eq) return;
	char *name = g_strndup(pair, eq - pair);
	SoupCookie *c = soup_cookie_new(name, eq + 1, ".roblox.com", "/", -1);
	soup_cookie_set_secure(c, TRUE);
	webkit_cookie_manager_add_cookie(webkit_web_context_get_cookie_manager(context), c, NULL, NULL, NULL);
	soup_cookie_free(c);
	g_free(name);
}

static gboolean onInput(GIOChannel *ch, GIOCondition cond, gpointer d) {
	(void)cond; (void)d;
	char *line = NULL;
	if (g_io_channel_read_line(ch, &line, NULL, NULL, NULL) != G_IO_STATUS_NORMAL) {
		gtk_main_quit(); // rbxrt is gone
		return FALSE;
	}
	g_strstrip(line);
	char *arg = strchr(line, ' ');
	if (arg) *arg++ = 0;
	gsize n = 0;
	char *raw = arg ? (char *)g_base64_decode(arg, &n) : NULL;
	char *text = g_strndup(raw ? raw : "", n);
	g_free(raw);
	if (!strcmp(line, "ua")) {
		webkit_settings_set_user_agent(webkit_web_view_get_settings(view), text);
	} else if (!strcmp(line, "title")) {
		gtk_window_set_title(GTK_WINDOW(window), *text ? text : "Roblox");
	} else if (!strcmp(line, "cookie")) {
		addCookie(text);
	} else if (!strcmp(line, "show") && arg) {
		shown = *arg == '1';
		if (shown) show(); else gtk_widget_hide(window);
	} else if (!strcmp(line, "open")) {
		if (shown) show(); else g_timeout_add_seconds(HIDDEN_SECONDS, onHiddenLong, NULL);
		webkit_web_view_load_uri(view, text);
	} else if (!strcmp(line, "close")) {
		gtk_main_quit();
	}
	g_free(text);
	g_free(line);
	return TRUE;
}

int main(int argc, char **argv) {
	g_setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1", FALSE); // blank pages on some drivers
	g_set_prgname("rbxrt-web");
	if (!gtk_init_check(&argc, &argv)) {
		fprintf(stderr, "rbxrt-web: no display\n");
		return 1;
	}
	context = webkit_web_context_new_ephemeral();
	WebKitUserContentManager *m = webkit_user_content_manager_new();
	const char *allow[] = {"https://roblox.com/*", "https://*.roblox.com/*", NULL};
	WebKitUserScript *bridge = webkit_user_script_new(
		"window.__globalRobloxAndroidBridge__ = {executeRoblox: function (s) {"
		" window.webkit.messageHandlers.rbxrt.postMessage(String(s)); }};",
		WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES, WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, allow, NULL);
	webkit_user_content_manager_add_script(m, bridge);
	webkit_user_script_unref(bridge);
	g_signal_connect(m, "script-message-received::rbxrt", G_CALLBACK(onMessage), NULL);
	webkit_user_content_manager_register_script_message_handler(m, "rbxrt");

	view = WEBKIT_WEB_VIEW(g_object_new(WEBKIT_TYPE_WEB_VIEW,
		"web-context", context, "user-content-manager", m, NULL));
	g_signal_connect(view, "load-changed", G_CALLBACK(onLoad), NULL);
	g_signal_connect(view, "load-failed", G_CALLBACK(onLoadFailed), NULL);
	g_signal_connect(view, "create", G_CALLBACK(onCreate), NULL);
	g_signal_connect(view, "decide-policy", G_CALLBACK(onPolicy), NULL);
	window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
	gtk_window_set_title(GTK_WINDOW(window), "Roblox");
	gtk_window_set_default_size(GTK_WINDOW(window), 520, 720);
	gtk_container_add(GTK_CONTAINER(window), GTK_WIDGET(view));
	g_signal_connect(window, "destroy", G_CALLBACK(gtk_main_quit), NULL);

	GIOChannel *in = g_io_channel_unix_new(0);
	g_io_add_watch(in, G_IO_IN | G_IO_HUP, onInput, NULL);
	gtk_main();
	printf("closed\n");
	return 0;
}
