package visualization

import (
	_ "embed"
	"html"
)

//go:embed fragment.css
var fragmentCSS string

// Document supplies the missing base styles of a visualize fragment. The
// fragment has an opaque origin, no host bridge and no access to other files.
// Only a bounded height is passed out of the frame to the native mobile views.
func Document(fragment string, ref Reference, dark bool) string {
	theme, background := "light", "#fff"
	if dark {
		theme, background = "dark", "#1d1e21"
	}
	width := "740px"
	if ref.Mode == "wide" {
		width = "1024px"
	}
	title := ref.Title
	if title == "" {
		title = "MyCode"
	}
	inner := `<!doctype html><html class="` + theme + `"><meta charset="utf-8"><style>` + fragmentCSS + `</style><body>` +
		fragment + `<script>
new ResizeObserver(() => parent.postMessage(Math.ceil(document.body.getBoundingClientRect().height), "*")).observe(document.body)
</script></body></html>`
	return `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; base-uri 'none'; form-action 'none'">
<meta name="referrer" content="no-referrer"><title>` + html.EscapeString(title) + `</title>
<style>html,body{height:100%;margin:0;background:` + background + `}
iframe{display:block;border:0;width:100%;max-width:` + width + `;height:100%;margin:auto}</style>
<script>addEventListener("message", e => {
 if(location.protocol !== "file:" && e.source === frames[0] && Number.isInteger(e.data) && e.data > 0 && e.data < 100000)
   document.title = "mycode-height-" + e.data
})</script>
<iframe title="` + html.EscapeString(title) + `" sandbox="allow-scripts" srcdoc="` + html.EscapeString(inner) + `"></iframe>`
}
