package teu

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The structure of a real results page, trimmed to two hits with made-up contents.
const resultsPage = `<html><body>
<p>Resultados 1 a 2 de 2</p>
<div class="listadoResult">
  <ul>
    <li class="resultado-busqueda">
      <p class="linea-dem">Suplemento de Notificaciones del Boletín Oficial del Estado <abbr title="número">núm.</abbr> 229, de 16/09/2026</p>
      <p class="linea-pub">BARCELONA - Ayuntamiento de Barcelona</p>
      <p>Anuncio de notificación de 13 de septiembre de 2026 en procedimiento de notificación de denuncias.</p>
      <ul>
        <li class="puntoPDF">
          <a href="/boe_n/dias/2026/09/16/not.php?id=BOE-N-2026-700001" title="Documento PDF">PDF (Referencia BOE-N-2026-700001)</a>
        </li>
      </ul>
    </li>
    <li class="resultado-busqueda">
      <p class="linea-dem">Suplemento de Notificaciones del Boletín Oficial del Estado <abbr title="número">núm.</abbr> 230, de 17/09/2026</p>
      <p class="linea-pub">MADRID - Ayuntamiento de Madrid</p>
      <p>Anuncio de notificación de 14 de septiembre de 2026 en procedimiento sancionador &amp; tráfico.</p>
      <ul>
        <li class="puntoPDF">
          <a href="/boe_n/dias/2026/09/17/not.php?id=BOE-N-2026-700002" title="Documento PDF">PDF (Referencia BOE-N-2026-700002)</a>
        </li>
      </ul>
    </li>
  </ul>
</div></body></html>`

const emptyPage = `<html><body><p>Resultados</p>
<p>No se han encontrado documentos que satisfagan sus criterios de búsqueda</p></body></html>`

func TestParse(t *testing.T) {
	got, err := Parse(resultsPage, "https://www.boe.es")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d notices, want 2", len(got))
	}
	first := got[0]
	want := Notice{
		ID:        "BOE-N-2026-700001",
		Bulletin:  "Suplemento de Notificaciones del Boletín Oficial del Estado núm. 229, de 16/09/2026",
		Publisher: "BARCELONA - Ayuntamiento de Barcelona",
		Title:     "Anuncio de notificación de 13 de septiembre de 2026 en procedimiento de notificación de denuncias.",
		URL:       "https://www.boe.es/boe_n/dias/2026/09/16/not.php?id=BOE-N-2026-700001",
	}
	if first != want {
		t.Errorf("first notice = %+v\nwant %+v", first, want)
	}
	if !strings.Contains(got[1].Title, "sancionador & tráfico") {
		t.Errorf("entities not decoded: %q", got[1].Title)
	}
}

func TestParseNothingFound(t *testing.T) {
	got, err := Parse(emptyPage, "https://www.boe.es")
	if err != nil || got != nil {
		t.Errorf("Parse(empty) = %v, %v; want nil, nil", got, err)
	}
}

func TestParseUnknownPage(t *testing.T) {
	for _, page := range []string{"<html>maintenance</html>", "<p>Resultados</p><div>new layout</div>"} {
		if _, err := Parse(page, "https://www.boe.es"); err == nil {
			t.Errorf("Parse(%q) gave no error", page)
		}
	}
}

func TestSearchSendsTheQuery(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("dato[0]")
		w.Write([]byte(resultsPage))
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), Base: srv.URL + "/notificaciones/notificaciones.php"}
	got, err := c.Search(context.Background(), `"1234 ABC"`)
	if err != nil {
		t.Fatal(err)
	}
	if query != `"1234 ABC"` {
		t.Errorf("sent query %q", query)
	}
	if len(got) != 2 || !strings.HasPrefix(got[0].URL, srv.URL+"/boe_n/") {
		t.Errorf("got %+v", got)
	}
}

func TestSearchHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), Base: srv.URL}
	if _, err := c.Search(context.Background(), "1234ABC"); err == nil {
		t.Error("no error on 503")
	}
}

func TestSearchErrorHidesTheQuery(t *testing.T) {
	c := &Client{HTTP: &http.Client{}, Base: "http://127.0.0.1:1/notificaciones.php"}
	_, err := c.Search(context.Background(), "87654321X")
	if err == nil || strings.Contains(err.Error(), "87654321X") {
		t.Errorf("error = %v", err)
	}
}
