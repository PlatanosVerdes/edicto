package main

import (
	"context"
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
	id := f.next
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

const noHits = `<p>Resultados</p><p>No se han encontrado documentos</p>`

func newTestApp(t *testing.T) (*app, *fakeTelegram) {
	t.Helper()
	tg := &fakeTelegram{}
	tgSrv := httptest.NewServer(tg)
	teuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, noHits)
	}))
	t.Cleanup(tgSrv.Close)
	t.Cleanup(teuSrv.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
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

func TestAddThroughThePrompt(t *testing.T) {
	a, tg := newTestApp(t)
	ctx := context.Background()

	a.onMessage(ctx, "/edicto_alta")
	if !strings.Contains(tg.last(), "Nueva matrícula") {
		t.Fatalf("no prompt: %q", tg.last())
	}
	a.onMessage(ctx, "1234 abc Coche de Ana")
	st := a.st.Snapshot()
	if len(st.Vehicles) != 1 || st.Vehicles[0] != (store.Vehicle{Plate: "1234ABC", Name: "Coche de Ana"}) {
		t.Fatalf("vehicles = %+v", st.Vehicles)
	}
	if got := tg.last(); !strings.HasPrefix(got, "editMessageText") || !strings.Contains(got, "No aparece en ningún anuncio") {
		t.Errorf("result not edited into the prompt: %q", got)
	}
	if !st.LastCheck.IsZero() {
		t.Error("a new plate's search counted as the daily check")
	}

	before := len(tg.texts())
	a.onMessage(ctx, "hola")
	if len(tg.texts()) != before {
		t.Error("plain text without a prompt got an answer")
	}
}

func TestInvalidPlateKeepsThePrompt(t *testing.T) {
	a, tg := newTestApp(t)
	ctx := context.Background()
	a.onMessage(ctx, "/edicto_alta")
	a.onMessage(ctx, "no sé")
	if !strings.Contains(tg.last(), "no parece una matrícula") {
		t.Fatalf("no error shown: %q", tg.last())
	}
	a.onMessage(ctx, "B-1234-XY")
	if st := a.st.Snapshot(); len(st.Vehicles) != 1 || st.Vehicles[0].Plate != "B1234XY" {
		t.Errorf("second try not taken: %+v", st.Vehicles)
	}
}

func TestDeleteAsksFirst(t *testing.T) {
	a, tg := newTestApp(t)
	ctx := context.Background()
	a.st.Add(store.Vehicle{Plate: "1234ABC"})

	a.onButton(ctx, "cb", cbDelete+"1234ABC", 7)
	if !strings.Contains(tg.last(), "¿Dejo de vigilar") {
		t.Fatalf("no confirmation: %q", tg.last())
	}
	if len(a.st.Snapshot().Vehicles) != 1 {
		t.Fatal("deleted before confirming")
	}
	a.onButton(ctx, "cb", cbDeleteYes+"1234ABC", 7)
	if len(a.st.Snapshot().Vehicles) != 0 {
		t.Error("not deleted after confirming")
	}
}

func TestRenameThroughThePrompt(t *testing.T) {
	a, _ := newTestApp(t)
	ctx := context.Background()
	a.st.Add(store.Vehicle{Plate: "1234ABC", Name: "viejo"})

	a.onButton(ctx, "cb", cbRename+"1234ABC", 7)
	a.onMessage(ctx, "  Furgo   del   curro ")
	if got := a.st.Snapshot().Vehicles[0].Name; got != "Furgo del curro" {
		t.Errorf("name = %q", got)
	}
	a.onButton(ctx, "cb", cbNoName+"1234ABC", 7)
	if got := a.st.Snapshot().Vehicles[0].Name; got != "" {
		t.Errorf("name after clearing = %q", got)
	}
}

func TestPanelEscapesHTML(t *testing.T) {
	a, tg := newTestApp(t)
	a.st.Add(store.Vehicle{Plate: "1234ABC", Name: "<b>&"})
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
