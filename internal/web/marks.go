package web

import (
	"fmt"
	"html/template"
	"strings"
)

// Small drawings: marks, filled layers for a severity, and bars for everything that advances. What is done is solid, and what is
// still to come is dashed. The policy of the page allows no inline styles, so all widths are attributes of SVG. Nothing here
// takes a text, so nothing here can carry one of a stranger.

const ring = `<circle cx="8" cy="8" r="6.5"/>`

func drawn(shape string, size int) template.HTML {
	return template.HTML(fmt.Sprintf(`<svg class="mark" width="%d" height="%d" viewBox="0 0 16 16" fill="none" stroke="currentColor" `+ //nolint:gosec // fixed texts
		`stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">%s</svg>`, size, size, shape))
}

var marks = map[string]template.HTML{
	"alert":   drawn(ring+`<path d="M8 4.5v4M8 11.3v.1"/>`, 16),
	"clock":   drawn(ring+`<path d="M8 4.5V8l2.5 1.5"/>`, 16),
	"cross":   drawn(`<path d="M3.5 3.5l9 9M12.5 3.5l-9 9"/>`, 16),
	"file":    drawn(`<path d="M4 2h5l3 3v9H4zM9 2v3h3"/>`, 16),
	"info":    drawn(ring+`<path d="M8 7.3v4M8 4.6v.1"/>`, 20),
	"lock":    drawn(`<rect x="3" y="7" width="10" height="7"/><path d="M5 7V5a3 3 0 0 1 6 0v2"/>`, 16),
	"offered": drawn(`<circle cx="8" cy="8" r="6" stroke-dasharray="2.5 2.5"/>`, 16),
	"out":     drawn(`<path d="M6 3h7v7M13 3 4 12"/>`, 12),
	"pause":   drawn(`<path d="M5.5 3v10M10.5 3v10"/>`, 16),
	"tick":    drawn(`<path d="M2.5 8.5l3.5 3.5 7.5-8"/>`, 16),
	// The claws in the tunnel, next to the name.
	"brand": `<svg class="mark" width="28" height="28" viewBox="0 0 28 28" fill="none" stroke-width="2.4" aria-hidden="true">` +
		`<path class="arch" d="M3 24V14a11 11 0 0 1 22 0v10"/><path class="claws" d="M10 11l-2 12M15 9l-2.4 15M20 11l-2.4 12" stroke-linecap="round"/></svg>`,
	// The logo of GitHub, from its Octicons (MIT license, Copyright GitHub Inc.).
	"github": `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M10.226 17.284c-2.965-.36-5.054-2.493-5.054-5.256 0-1.123.404-2.336 1.078-3.144-.292-.741-.247-2.314.09-2.965.898-.112 2.111.36 2.83 1.01.853-.269 1.752-.404 2.853-.404 1.1 0 1.999.135 2.807.382.696-.629 1.932-1.1 2.83-.988.315.606.36 2.179.067 2.942.72.854 1.101 2 1.101 3.167 0 2.763-2.089 4.852-5.098 5.234.763.494 1.28 1.572 1.28 2.807v2.336c0 .674.561 1.056 1.235.786 4.066-1.55 7.255-5.615 7.255-10.646C23.5 6.188 18.334 1 11.978 1 5.62 1 .5 6.188.5 12.545c0 4.986 3.167 9.12 7.435 10.669.606.225 1.19-.18 1.19-.786V20.63a2.9 2.9 0 0 1-1.078.224c-1.483 0-2.359-.808-2.987-2.313-.247-.607-.517-.966-1.034-1.033-.27-.023-.359-.135-.359-.27 0-.27.45-.471.898-.471.652 0 1.213.404 1.797 1.235.45.651.921.943 1.483.943.561 0 .92-.202 1.437-.719.382-.381.674-.718.944-.943"/></svg>`,
}

func mark(name string) (template.HTML, error) {
	found, known := marks[name]
	if !known {
		return "", fmt.Errorf("there is no mark %q", name)
	}
	return found, nil
}

// layers show how heavy a finding is, without a colour. They always stand beside the word.
func layers(severity string) template.HTML {
	filled := map[string]int{"low": 1, "medium": 2, "high": 3, "critical": 4}[severity]
	var out strings.Builder
	out.WriteString(`<svg class="mark" width="14" height="15" viewBox="0 0 14 15" fill="currentColor" aria-hidden="true">`)
	for row := range 4 {
		if row < filled {
			fmt.Fprintf(&out, `<rect y="%d" width="14" height="3"/>`, 4*row)
		} else {
			fmt.Fprintf(&out, `<rect y="%d" width="14" height="1" opacity=".5"/>`, 4*row+1)
		}
	}
	out.WriteString("</svg>")
	return template.HTML(out.String()) //nolint:gosec // only numbers
}

// tunnel is a limit, of which a share from 0 to 1 is used. It ends in a wall.
func tunnel(share float64) template.HTML {
	return `<div class="tunnel" aria-hidden="true">` + dug([][2]float64{{0, 100 * min(1, max(0, share))}}) + `<span class="wall"></span></div>`
}

// partsBar shows how many parts are done. Many of them become one piece.
func partsBar(done, total int) template.HTML {
	const single = 40 // up to so many are drawn one by one
	if total <= 0 {
		return ""
	}
	each := 100 / float64(total)
	pieces := [][2]float64{{0, float64(done) * each}}
	if total <= single {
		pieces = nil
		for number := range done {
			pieces = append(pieces, [2]float64{float64(number) * each, each - 0.3})
		}
	}
	return `<div class="tunnel closed" aria-hidden="true">` + dug(pieces) + `</div>`
}

// dug has the start and the width of its pieces in percent.
func dug(pieces [][2]float64) template.HTML {
	var out strings.Builder
	out.WriteString(`<svg class="dug" width="100%" height="100%">`)
	for _, piece := range pieces {
		fmt.Fprintf(&out, `<rect x="%.2f%%" width="%.2f%%" height="100%%"/>`, piece[0], piece[1])
	}
	out.WriteString("</svg>")
	return template.HTML(out.String()) //nolint:gosec // only numbers
}
