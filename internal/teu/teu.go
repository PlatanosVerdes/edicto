// Package teu searches the BOE's Tablón Edictal Único, where a notice lands when a letter could
// not be delivered. Its full-text search reads the notices' PDFs, plates included.
package teu

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const searchURL = "https://www.boe.es/notificaciones/notificaciones.php"

// Notice is one search result.
type Notice struct {
	ID        string // BOE-N-2026-701303
	Bulletin  string // Suplemento de Notificaciones ... núm. 229, de 16/09/2026
	Publisher string // BARCELONA - Ayuntamiento de Barcelona
	Title     string
	URL       string
}

type Client struct {
	HTTP *http.Client
	Base string
}

var (
	resultBlock = regexp.MustCompile(`(?s)<li class="resultado-busqueda">(.*?)</ul>\s*</li>`)
	bulletin    = regexp.MustCompile(`(?s)<p class="linea-dem">(.*?)</p>`)
	publisher   = regexp.MustCompile(`(?s)<p class="linea-pub">(.*?)</p>`)
	title       = regexp.MustCompile(`(?s)<p>(.*?)</p>`)
	link        = regexp.MustCompile(`href="(/boe_n/dias/[^"]+id=(BOE-N-[0-9A-Za-z-]+))"`)
	tags        = regexp.MustCompile(`<[^>]+>`)
	noResults   = "No se han encontrado documentos"
	resultsHead = "Resultados"
)

// Search runs one full-text query, first page only: 500 hits for a plate means a broken query.
func (c *Client) Search(ctx context.Context, query string) ([]Notice, error) {
	base := c.Base
	if base == "" {
		base = searchURL
	}
	form := url.Values{
		"campo[0]":  {"DOC"},
		"dato[0]":   {query},
		"page_hits": {"500"},
		"accion":    {"Buscar"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+form.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; edicto)")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// The URL holds the query, a DNI maybe; keep it out of errors and logs.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return nil, uerr.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TEU answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return Parse(string(body), searchOrigin(base))
}

// Parse reads a results page. A page that is neither results nor "nothing found" is an error, so
// a redesign of the site shows up instead of reading as a clean day.
func Parse(page, origin string) ([]Notice, error) {
	if strings.Contains(page, noResults) {
		return nil, nil
	}
	if !strings.Contains(page, resultsHead) {
		return nil, errors.New("the TEU page has neither results nor a no-results notice")
	}
	var notices []Notice
	for _, block := range resultBlock.FindAllStringSubmatch(page, -1) {
		m := link.FindStringSubmatch(block[1])
		if m == nil {
			continue
		}
		n := Notice{ID: m[2], URL: origin + html.UnescapeString(m[1])}
		if b := bulletin.FindStringSubmatch(block[1]); b != nil {
			n.Bulletin = text(b[1])
		}
		if p := publisher.FindStringSubmatch(block[1]); p != nil {
			n.Publisher = text(p[1])
		}
		if t := title.FindStringSubmatch(stripped(block[1])); t != nil {
			n.Title = text(t[1])
		}
		notices = append(notices, n)
	}
	if len(notices) == 0 {
		return nil, errors.New("the TEU page lists results but none could be read")
	}
	return notices, nil
}

// stripped drops the two classed paragraphs so the plain <p> left is the title.
func stripped(block string) string {
	block = bulletin.ReplaceAllString(block, "")
	return publisher.ReplaceAllString(block, "")
}

func text(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(s, ""))), " ")
}

func searchOrigin(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return "https://www.boe.es"
	}
	return u.Scheme + "://" + u.Host
}
