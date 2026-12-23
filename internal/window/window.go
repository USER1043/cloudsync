// Package window shows CloudSync's window: one built-in web page, page.html,
// in a window of its own. The page only draws what it is given and reports
// clicks; nothing is served over the network and it can't load anything.
//
// Linux: GTK 3 and WebKitGTK, loaded when the window opens, so CloudSync
// still runs where they aren't installed. Windows can show the same page
// with WebView2 (ISSUES.md #24).
package window

import _ "embed"

//go:embed page.html
var page string

// Page is what happens around the page. The callbacks run on goroutines of
// their own.
type Page struct {
	Title   string
	Ready   func(w *Window)   // the page can take Show calls
	Message func(json string) // the page's send(...)
}
