// Rendering of a diff report as a standalone HTML document: inline
// CSS, no external assets, no JavaScript. All snapshot-derived values
// go through html.EscapeString before they hit the output.
//
// Deliberately built with strings.Builder instead of html/template:
// the structure is small and fixed, and hand-built HTML with explicit
// escaping is easy to audit and cannot fail at execution time.
package diff

import (
	"fmt"
	"html"
	"strings"
)

const htmlHeadOpen = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>`

const htmlHeadClose = `</title>
<style>
  :root {
    --bg: #0d1117;
    --panel: #161b22;
    --border: #30363d;
    --text: #e6edf3;
    --dim: #8b949e;
    --accent: #58a6ff;
    --green: #3fb950;
    --red: #f85149;
    --yellow: #d29922;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    padding: 32px 16px 64px;
    background: var(--bg);
    color: var(--text);
    font-family: ui-monospace, "JetBrains Mono", "Fira Code", Menlo, Consolas, monospace;
    font-size: 15px;
    line-height: 1.5;
  }
  .wrap { max-width: 980px; margin: 0 auto; }
  h1 { margin: 0 0 4px; font-size: 26px; font-weight: 700; color: var(--accent); }
  .meta { margin-bottom: 24px; color: var(--dim); font-size: 13px; }
  .meta strong { color: var(--text); font-weight: 600; }
  .banner {
    margin-bottom: 20px;
    padding: 10px 14px;
    border: 1px solid var(--yellow);
    border-radius: 8px;
    background: rgba(210, 153, 34, 0.08);
    color: var(--yellow);
    font-size: 13px;
  }
  .summary { margin-bottom: 24px; color: var(--dim); font-size: 14px; }
  .summary strong { color: var(--text); }
  .card {
    margin-bottom: 16px;
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--panel);
    overflow: hidden;
  }
  .card-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 12px 16px;
    border-bottom: 1px solid var(--border);
  }
  .card-head h2 { margin: 0; font-size: 16px; font-weight: 600; color: var(--accent); }
  .badge {
    padding: 2px 10px;
    border-radius: 999px;
    background: rgba(88, 166, 255, 0.12);
    color: var(--accent);
    font-size: 12px;
  }
  .row { padding: 8px 16px; border-bottom: 1px solid rgba(48, 54, 61, 0.6); font-size: 14px; }
  .row:last-child { border-bottom: none; }
  .sym { display: inline-block; width: 1.2em; font-weight: 700; }
  .added { color: var(--green); }
  .removed { color: var(--red); }
  .changed > summary { color: var(--accent); cursor: pointer; }
  .changed > summary .count { color: var(--dim); font-size: 13px; }
  .changed pre {
    margin: 8px 0 0;
    padding: 8px 12px;
    border-radius: 6px;
    background: var(--bg);
    color: var(--dim);
    font-size: 13px;
    white-space: pre-wrap;
    overflow-x: auto;
  }
  .empty { color: var(--green); font-size: 15px; }
  footer { margin-top: 32px; color: var(--dim); font-size: 12px; text-align: center; }
  footer a { color: var(--dim); text-decoration: underline; }
  footer a:hover { color: var(--accent); }
  .tl-scroll { overflow-x: auto; }
  .tl {
    width: 100%;
    border-collapse: collapse;
    font-size: 13px;
  }
  .tl th, .tl td {
    padding: 6px 14px;
    text-align: right;
    white-space: nowrap;
    border-bottom: 1px solid rgba(48, 54, 61, 0.6);
  }
  .tl thead th { color: var(--dim); font-weight: 600; }
  .tl .tl-kind { text-align: left; color: var(--text); }
  .tl-total td { font-weight: 700; border-bottom: none; color: var(--text); }
  .tl-total .tl-kind { color: var(--accent); }
</style>
</head>
<body>
<div class="wrap">
`

// pageHead builds the document head with an escaped page title.
func pageHead(title string) string {
	return htmlHeadOpen + html.EscapeString(title) + htmlHeadClose
}

// RenderHTML renders the report as a standalone HTML document. The
// output is self-contained: inline CSS, no external resources, no
// JavaScript — drop it into a wiki, an issue or a static site.
func (r Report) RenderHTML() string {
	var b strings.Builder
	b.WriteString(pageHead("kubediff report"))

	esc := html.EscapeString

	fmt.Fprintf(&b, "<h1>kubediff report</h1>\n")
	fmt.Fprintf(&b, "<div class=\"meta\"><strong>%s</strong> &rarr; <strong>%s</strong> &middot; context <strong>%s</strong></div>\n",
		esc(r.OldAt), esc(r.NewAt), esc(r.OldContext))

	if r.ContextMismatch() {
		fmt.Fprintf(&b, "<div class=\"banner\">&#9888; Comparing context <strong>%s</strong> against <strong>%s</strong> &mdash; snapshots come from different clusters.</div>\n",
			esc(r.OldContext), esc(r.NewContext))
	}

	if !r.HasChanges() {
		b.WriteString("<p class=\"empty\">No changes &mdash; clusters are identical.</p>\n")
	} else {
		fmt.Fprintf(&b, "<div class=\"summary\"><strong>%s:</strong> %s</div>\n",
			plural(totalChanges(r), "change"), esc(r.SummaryLine()))

		for _, k := range r.Kinds {
			if !k.HasChanges() {
				continue
			}
			b.WriteString("<section class=\"card\">\n")
			fmt.Fprintf(&b, "  <div class=\"card-head\"><h2>%s</h2><span class=\"badge\">%s</span></div>\n",
				esc(k.Kind), plural(countKind(k), "change"))

			for _, id := range k.Added {
				fmt.Fprintf(&b, "  <div class=\"row added\"><span class=\"sym\">+</span>%s</div>\n", esc(id))
			}
			for _, id := range k.Removed {
				fmt.Fprintf(&b, "  <div class=\"row removed\"><span class=\"sym\">-</span>%s</div>\n", esc(id))
			}
			for _, obj := range k.Changed {
				b.WriteString("  <details class=\"row changed\">\n")
				fmt.Fprintf(&b, "    <summary><span class=\"sym\">~</span>%s <span class=\"count\">(%s)</span></summary>\n",
					esc(obj.ID()), plural(len(obj.Fields), "field"))
				b.WriteString("    <pre>")
				for i, f := range obj.Fields {
					if i > 0 {
						b.WriteString("\n")
					}
					b.WriteString(esc(f.String()))
				}
				b.WriteString("</pre>\n  </details>\n")
			}
			b.WriteString("</section>\n")
		}
	}

	b.WriteString("<footer>generated by <a href=\"https://github.com/mrtoadie/go-kubediff\">kubediff</a></footer>\n</div>\n</body>\n</html>\n")
	return b.String()
}
