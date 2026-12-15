package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PlatanosVerdes/edicto/internal/ident"
	"github.com/PlatanosVerdes/edicto/internal/store"
	"github.com/PlatanosVerdes/edicto/internal/telegram"
	"github.com/PlatanosVerdes/edicto/internal/teu"
)

type call struct {
	Method string
	Params map[string]any
}

type fakeTelegram struct {
	mu    sync.Mutex
	calls []call
	next  int64
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var params map[string]any
	json.NewDecoder(r.Body).Decode(&params)
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	f.mu.Lock()
	f.calls = append(f.calls, call{method, params})
	f.next++
	id := 100 + f.next
	f.mu.Unlock()
	if method == "sendMessage" {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": id}})
		return
	}
	io.WriteString(w, `{"ok":true,"result":true}`)
}

func (f *fakeTelegram) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if t, ok := c.Params["text"].(string); ok && c.Method != "answerCallbackQuery" {
			out = append(out, c.Method+": "+t)
		}
	}
	return out
}

func (f *fakeTelegram) last() string {
	t := f.texts()
	if len(t) == 0 {
		return ""
	}
	return t[len(t)-1]
}

func (f *fakeTelegram) any(sub string) string {
	for _, t := range f.texts() {
		if strings.Contains(t, sub) {
			return t
		}
	}
	return ""
}

// raw is every byte sent to Telegram: texts, buttons and their data.
func (f *fakeTelegram) raw() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(f.calls)
	return string(b)
}

func (f *fakeTelegram) deleted() []float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []float64
	for _, c := range f.calls {
		if c.Method == "deleteMessage" {
			ids = append(ids, c.Params["message_id"].(float64))
		}
	}
	return ids
}

func contains(ids []float64, id float64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

var testStateKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))

const noHits = `<p>Resultados</p><p>No se han encontrado documentos</p>`

func oneHit(id string) string {
	return `<p>Resultados 1 a 1 de 1</p><ul><li class="resultado-busqueda">
<p class="linea-dem">Suplemento núm. 1, de 01/12/2026</p><p class="linea-pub">BARCELONA - Ayuntamiento de Barcelona</p>
<p>Anuncio de notificación de denuncias.</p><ul><li class="puntoPDF">
<a href="/boe_n/dias/2026/12/01/not.php?id=` + id + `">PDF</a></li></ul></li></ul>`
}

// newTestApp answers TEU queries with teuPage, or with nothing found when it is nil.
func newTestApp(t *testing.T, teuPage func(query string) string) (*app, *fakeTelegram) {
	t.Helper()
	tg := &fakeTelegram{}
	tgSrv := httptest.NewServer(tg)
	teuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := noHits
		if teuPage != nil {
			page = teuPage(r.URL.Query().Get("dato[0]"))
		}
		io.WriteString(w, page)
	}))
	t.Cleanup(tgSrv.Close)
	t.Cleanup(teuSrv.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"), testStateKey)
	if err != nil {
		t.Fatal(err)
	}
	return &app{
		cfg: config{chat: 42, checkAt: 9 * time.Hour},
		st:  st,
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		teu: &teu.Client{HTTP: teuSrv.Client(), Base: teuSrv.URL},
		bot: &telegram.Bot{Token: "T", Chat: 42, HTTP: tgSrv.Client(), APIURL: tgSrv.URL + "/bot"},
	}, tg
}

func TestAddVehicleThroughTheMenu(t *testing.T) {
	a, tg := newTestApp(t, nil)
	ctx := context.Background()

	a.onMessage(ctx, 1, "/edicto_alta")
	if !strings.Contains(tg.last(), "¿Qué quieres vigilar?") {
		t.Fatalf("no menu: %q", tg.last())
	}
	a.onButton(ctx, "cb", cbAddPlate, 7)
	if !strings.Contains(tg.last(), "Nuevo vehículo") {
		t.Fatalf("no question: %q", tg.last())
	}
	a.onMessage(ctx, 2, "1234 abc Coche de Ana")
	st := a.st.Snapshot()
	if len(st.Watches) != 1 || st.Watches[0] != (store.Watch{Kind: ident.Plate, ID: "1234ABC", Name: "Coche de Ana"}) {
		t.Fatalf("watches = %+v", st.Watches)
	}
	if c := tg.any("✅ Guardado"); !strings.Contains(c, "1234ABC Coche de Ana") || strings.Contains(c, "He borrado") {
		t.Errorf("confirmation = %q", c)
	}
	if !strings.Contains(tg.last(), "No aparece en ningún anuncio") {
		t.Errorf("result = %q", tg.last())
	}
	if d := tg.deleted(); !contains(d, 7) || contains(d, 2) {
		t.Errorf("deleted = %v, want the question (7) and not the plate's message", d)
	}
	if !st.LastCheck.IsZero() {
		t.Error("a new watch's search counted as the daily check")
	}

	before := len(tg.texts())
	a.onMessage(ctx, 3, "hola")
	if len(tg.texts()) != before {
		t.Error("plain text without a question got an answer")
	}
}

func TestWrongAnswersKeepTheQuestion(t *testing.T) {
	a, tg := newTestApp(t, nil)
	ctx := context.Background()
	a.onButton(ctx, "cb", cbAddPlate, 7)

	a.onMessage(ctx, 2, "no sé")
	if !strings.Contains(tg.last(), "No es una matrícula") {
		t.Fatalf("no error shown: %q", tg.last())
	}
	a.onMessage(ctx, 3, "87654321X Juan Palazios Gracia")
	if !strings.Contains(tg.last(), "Eso es un DNI/NIE, no una matrícula") || !contains(tg.deleted(), 3) {
		t.Errorf("a DNI in the vehicle question: %q, deleted %v", tg.last(), tg.deleted())
	}
	a.onMessage(ctx, 4, "B-1234-XY")
	if st := a.st.Snapshot(); len(st.Watches) != 1 || st.Watches[0].ID != "B1234XY" {
		t.Errorf("third try not taken: %+v", st.Watches)
	}
}

func TestPersonNeedsAFullName(t *testing.T) {
	a, tg := newTestApp(t, nil)
	ctx := context.Background()
	a.onButton(ctx, "cb", cbAddPerson, 7)

	a.onMessage(ctx, 2, "87654321x Yo")
	if !strings.Contains(tg.last(), "Falta el nombre y al menos un apellido") || !contains(tg.deleted(), 2) {
		t.Fatalf("no name: %q, deleted %v", tg.last(), tg.deleted())
	}
	if !strings.Contains(tg.last(), "He borrado tu mensaje") {
		t.Errorf("the error does not say the message was deleted: %q", tg.last())
	}
	a.onMessage(ctx, 3, "87654321x juan palazios gracia")
	st := a.st.Snapshot()
	if len(st.Watches) != 1 || st.Watches[0] != (store.Watch{Kind: ident.Person, ID: "87654321X", Name: "juan palazios gracia"}) {
		t.Fatalf("watches = %+v", st.Watches)
	}
	c := tg.any("✅ Guardado")
	if !strings.Contains(c, "*****321X juan P.G.") || !strings.Contains(c, "He borrado tu mensaje") {
		t.Errorf("confirmation = %q", c)
	}
	if d := tg.deleted(); !contains(d, 3) || !contains(d, 7) {
		t.Errorf("deleted = %v", d)
	}

	a.showPanel(ctx, 0, "")
	ref := a.st.Ref("87654321X")
	a.onButton(ctx, "cb", cbRename+ref, 9)
	a.onButton(ctx, "cb", cbDelete+ref, 9)
	a.checkNow(ctx, 0)
	if all := strings.ToLower(tg.raw()); strings.Contains(all, "87654321") || strings.Contains(all, "palazios") {
		t.Errorf("the DNI or the surname reached Telegram: %s", all)
	}
}

func TestPersonFromTheCommand(t *testing.T) {
	a, tg := newTestApp(t, nil)
	a.onMessage(context.Background(), 5, "/edicto_alta 87654321X María José García de la Fuente")
	st := a.st.Snapshot()
	if len(st.Watches) != 1 || st.Watches[0].Name != "María José García de la Fuente" {
		t.Fatalf("watches = %+v", st.Watches)
	}
	if !contains(tg.deleted(), 5) || !strings.Contains(tg.any("✅"), "*****321X María José G.F.") {
		t.Errorf("deleted %v, confirmation %q", tg.deleted(), tg.any("✅"))
	}
}

func TestCases(t *testing.T) {
	a, tg := newTestApp(t, nil)
	ctx := context.Background()
	a.onButton(ctx, "cb", cbAddCase, 7)
	a.onMessage(ctx, 2, "2026sach1234567 Radar Ronda")
	a.onMessage(ctx, 3, "/edicto_alta expediente 2026/123456")
	st := a.st.Snapshot()
	if len(st.Watches) != 2 || st.Watches[0] != (store.Watch{Kind: ident.Case, ID: "2026SACH1234567", Name: "Radar Ronda"}) ||
		st.Watches[1].ID != "2026/123456" {
		t.Fatalf("watches = %+v", st.Watches)
	}
	if d := tg.deleted(); contains(d, 2) || contains(d, 3) {
		t.Errorf("a file number's message was deleted: %v", d)
	}
	a.showPanel(ctx, 0, "")
	if p := tg.last(); !strings.Contains(p, "Expedientes") || !strings.Contains(p, "2026SACH1234567") {
		t.Errorf("panel = %q", p)
	}
}

func TestNameHitsArePossibleMatches(t *testing.T) {
	a, tg := newTestApp(t, func(q string) string {
		switch {
		case strings.Contains(q, "Palazios"):
			return oneHit("BOE-N-2026-1")
		case strings.Contains(q, "87654321"):
			return oneHit("BOE-N-2026-2")
		}
		return noHits
	})
	a.onMessage(context.Background(), 1, "/edicto_alta 87654321X Juan Palazios Gracia")
	byName, byID := tg.any("Posible coincidencia por nombre"), tg.any("aparece en el Tablón Edictal")
	if byName == "" || byID == "" {
		t.Fatalf("messages:\n%s", strings.Join(tg.texts(), "\n"))
	}
	if !strings.Contains(byName, "Comprueba en el PDF que es esta persona") {
		t.Errorf("name hit = %q", byName)
	}
	if !strings.Contains(tg.last(), "Aparece en 2 anuncio(s)") {
		t.Errorf("summary = %q", tg.last())
	}
}

func TestPanelFlagsAPersonWithoutSurnames(t *testing.T) {
	a, tg := newTestApp(t, nil)
	a.st.Add(store.Watch{Kind: ident.Person, ID: "87654321X", Name: "Yo"})
	a.showPanel(context.Background(), 0, "")
	if p := tg.last(); !strings.Contains(p, "Faltan nombre y apellidos") || !strings.Contains(p, "*****321X") {
		t.Errorf("panel = %q", p)
	}
	if qs := queries(a.st.Snapshot().Watches[0]); len(qs) != 3 {
		t.Errorf("a person without surnames is searched by name: %+v", qs)
	}
}

func TestRenamePersonNeedsAFullName(t *testing.T) {
	a, tg := newTestApp(t, nil)
	ctx := context.Background()
	a.st.Add(store.Watch{Kind: ident.Person, ID: "87654321X", Name: "Yo"})
	a.onButton(ctx, "cb", cbRename+a.st.Ref("87654321X"), 7)
	a.onMessage(ctx, 2, "Juan")
	if !strings.Contains(tg.last(), "Falta el nombre") {
		t.Fatalf("accepted a single word: %q", tg.last())
	}
	a.onMessage(ctx, 3, "Juan Palazios Gracia")
	if got := a.st.Snapshot().Watches[0].Name; got != "Juan Palazios Gracia" {
		t.Errorf("name = %q", got)
	}
	if !strings.Contains(tg.last(), "✅ Guardado: <b>*****321X Juan P.G.</b>") {
		t.Errorf("confirmation = %q", tg.last())
	}
}

func TestDeleteAsksFirst(t *testing.T) {
	a, tg := newTestApp(t, nil)
	ctx := context.Background()
	a.st.Add(store.Watch{Kind: ident.Plate, ID: "1234ABC"})
	ref := a.st.Ref("1234ABC")

	a.onButton(ctx, "cb", cbDelete+ref, 7)
	if !strings.Contains(tg.last(), "¿Dejo de vigilar") {
		t.Fatalf("no confirmation: %q", tg.last())
	}
	if len(a.st.Snapshot().Watches) != 1 {
		t.Fatal("deleted before confirming")
	}
	a.onButton(ctx, "cb", cbDeleteYes+ref, 7)
	if len(a.st.Snapshot().Watches) != 0 {
		t.Error("not deleted after confirming")
	}
}

func TestRenameAndClearAPlate(t *testing.T) {
	a, _ := newTestApp(t, nil)
	ctx := context.Background()
	a.st.Add(store.Watch{Kind: ident.Plate, ID: "1234ABC", Name: "viejo"})
	ref := a.st.Ref("1234ABC")

	a.onButton(ctx, "cb", cbRename+ref, 7)
	a.onMessage(ctx, 2, "  Furgo   del   curro ")
	if got := a.st.Snapshot().Watches[0].Name; got != "Furgo del curro" {
		t.Errorf("name = %q", got)
	}
	a.onButton(ctx, "cb", cbNoName+ref, 7)
	if got := a.st.Snapshot().Watches[0].Name; got != "" {
		t.Errorf("name after clearing = %q", got)
	}
}

func TestPanelEscapesHTML(t *testing.T) {
	a, tg := newTestApp(t, nil)
	a.st.Add(store.Watch{Kind: ident.Plate, ID: "1234ABC", Name: "<b>&"})
	a.showPanel(context.Background(), 0, "")
	if got := tg.last(); !strings.Contains(got, "&lt;b&gt;&amp;") {
		t.Errorf("name not escaped: %q", got)
	}
}

func TestWhen(t *testing.T) {
	madrid, _ := time.LoadLocation("Europe/Madrid")
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, madrid)
	tests := map[time.Time]string{
		time.Date(2026, 12, 15, 9, 0, 0, 0, madrid):  "hoy a las 09:00",
		time.Date(2026, 12, 14, 23, 5, 0, 0, madrid): "ayer a las 23:05",
		time.Date(2026, 12, 2, 9, 0, 0, 0, madrid):   "el 02/12",
	}
	for in, want := range tests {
		if got := when(in, now); got != want {
			t.Errorf("when(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchOneRow(t *testing.T) {
	var asked []string
	a, tg := newTestApp(t, func(q string) string {
		asked = append(asked, q)
		if q == "1234ABC" {
			return oneHit("BOE-N-2026-9")
		}
		return noHits
	})
	ctx := context.Background()
	a.st.Add(store.Watch{Kind: ident.Plate, ID: "1234ABC", Name: "Coche"})
	a.showPanel(ctx, 0, "")
	if strings.Contains(tg.raw(), cbCheck+`"`) {
		t.Error("a single watch got a search-all button")
	}
	a.st.Add(store.Watch{Kind: ident.Plate, ID: "5678DEF", Name: "Moto"})
	a.showPanel(ctx, 0, "")
	if !strings.Contains(tg.raw(), "Buscar todo") {
		t.Error("no search-all button with two watches")
	}

	a.onButton(ctx, "cb", cbCheckOne+a.st.Ref("1234ABC"), 9)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(tg.last(), "1234ABC Coche: 1 anuncio(s) nuevo(s)") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(tg.last(), "1234ABC Coche: 1 anuncio(s) nuevo(s)") {
		t.Fatalf("panel = %q", tg.last())
	}
	for _, q := range asked {
		if strings.Contains(q, "5678") {
			t.Errorf("searched the other row too: %q", q)
		}
	}
	if !a.st.Snapshot().LastCheck.IsZero() {
		t.Error("a row's search counted as the daily check")
	}
}
