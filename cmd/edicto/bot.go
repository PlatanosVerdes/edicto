package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/PlatanosVerdes/edicto/internal/plate"
	"github.com/PlatanosVerdes/edicto/internal/store"
	"github.com/PlatanosVerdes/edicto/internal/telegram"
	"github.com/PlatanosVerdes/edicto/internal/teu"
)

// Button data carries the edicto_ prefix, so switchboard routes the presses here.
const (
	cbList      = "edicto_list"
	cbAdd       = "edicto_add"
	cbCheck     = "edicto_check"
	cbCancel    = "edicto_cancel"
	cbRename    = "edicto_ren:"
	cbNoName    = "edicto_noname:"
	cbDelete    = "edicto_del:"
	cbDeleteYes = "edicto_delok:"

	promptTTL  = 10 * time.Minute
	maxNameLen = 40
)

// prompt is the question the bot is waiting a typed answer for. Plain text reaches edicto as
// switchboard's fallback, and is ignored unless a prompt is open.
type prompt struct {
	rename string // the plate being renamed; empty when adding one
	msgID  int64
	until  time.Time
}

type command struct {
	Name        string `json:"command"`
	Description string `json:"description"`
}

var commands = []command{
	{"edicto_lista", "Tus matrículas vigiladas"},
	{"edicto_alta", "Vigilar una matrícula nueva"},
	{"edicto_buscar", "Buscar ahora en el Tablón Edictal"},
}

func (a *app) serveCommands(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(commands)
}

func (a *app) serveUpdate(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var u telegram.Update
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&u); err != nil {
		http.Error(w, "bad update", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	// switchboard waits 15 s at most; searches take longer.
	switch {
	case u.Message != nil && u.Message.Chat.ID == a.cfg.chat:
		go a.onMessage(ctx, u.Message.Text)
	case u.Callback != nil && u.Callback.Message != nil && u.Callback.Message.Chat.ID == a.cfg.chat:
		go a.onButton(ctx, u.Callback.ID, u.Callback.Data, u.Callback.Message.MessageID)
	}
}

func (a *app) onMessage(ctx context.Context, text string) {
	name, args := parseCommand(text)
	if name == "" {
		a.onAnswer(ctx, text)
		return
	}
	a.setPrompt(nil)
	switch name {
	case "edicto", "edicto_lista", "edicto_start":
		a.showPanel(ctx, 0, "")
	case "edicto_alta":
		if len(args) == 0 {
			a.askPlate(ctx, 0)
		} else {
			a.addPlate(ctx, args, 0)
		}
	case "edicto_baja":
		p, _, err := splitPlate(args)
		if err != nil {
			a.showPanel(ctx, 0, "")
			return
		}
		a.confirmDelete(ctx, 0, p)
	case "edicto_buscar":
		a.checkNow(ctx, 0)
	}
}

func (a *app) onButton(ctx context.Context, callbackID, data string, msgID int64) {
	toast := ""
	defer func() {
		if err := a.bot.Answer(ctx, callbackID, toast); err != nil {
			a.log.Warn("could not answer the button", "err", err)
		}
	}()
	switch {
	case data == cbList:
		a.setPrompt(nil)
		a.showPanel(ctx, msgID, "")
	case data == cbCancel:
		a.setPrompt(nil)
		a.showPanel(ctx, msgID, "")
	case data == cbAdd:
		a.askPlate(ctx, msgID)
	case data == cbCheck:
		toast = "Buscando..."
		go a.checkNow(ctx, msgID)
	case strings.HasPrefix(data, cbRename):
		a.askName(ctx, msgID, strings.TrimPrefix(data, cbRename))
	case strings.HasPrefix(data, cbNoName):
		a.setPrompt(nil)
		p := strings.TrimPrefix(data, cbNoName)
		if _, err := a.st.Add(store.Vehicle{Plate: p}); err != nil {
			toast = "No he podido guardarlo"
			return
		}
		a.showPanel(ctx, msgID, "Nombre quitado de "+p+".")
	case strings.HasPrefix(data, cbDelete):
		a.confirmDelete(ctx, msgID, strings.TrimPrefix(data, cbDelete))
	case strings.HasPrefix(data, cbDeleteYes):
		p := strings.TrimPrefix(data, cbDeleteYes)
		if _, err := a.st.Remove(p); err != nil {
			toast = "No he podido quitarla"
			return
		}
		toast = p + " quitada"
		a.showPanel(ctx, msgID, "Ya no vigilo "+p+".")
	}
}

// onAnswer takes typed text as the answer to the open prompt.
func (a *app) onAnswer(ctx context.Context, text string) {
	pr := a.currentPrompt()
	if pr == nil {
		return
	}
	if pr.rename != "" {
		name := strings.Join(strings.Fields(text), " ")
		if len([]rune(name)) > maxNameLen {
			name = string([]rune(name)[:maxNameLen])
		}
		a.setPrompt(nil)
		if _, err := a.st.Add(store.Vehicle{Plate: pr.rename, Name: name}); err != nil {
			a.send(ctx, "No he podido guardar el nombre: "+esc(err.Error()), nil)
			return
		}
		a.showPanel(ctx, pr.msgID, "Nombre guardado.")
		return
	}
	a.addPlate(ctx, strings.Fields(text), pr.msgID)
}

func (a *app) setPrompt(p *prompt) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.waiting = p
}

func (a *app) currentPrompt() *prompt {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.waiting == nil || time.Now().After(a.waiting.until) {
		a.waiting = nil
		return nil
	}
	return a.waiting
}

var cancelKeyboard = telegram.Keyboard{{{Text: "Cancelar", Data: cbCancel}}}

func (a *app) askPlate(ctx context.Context, msgID int64) {
	text := "<b>Nueva matrícula</b>\n\nEscríbeme la matrícula y, si quieres, un nombre detrás.\n" +
		"Por ejemplo: <code>1234ABC Coche</code>"
	id := a.show(ctx, msgID, text, cancelKeyboard)
	a.setPrompt(&prompt{msgID: id, until: time.Now().Add(promptTTL)})
}

func (a *app) askName(ctx context.Context, msgID int64, p string) {
	text := fmt.Sprintf("¿Qué nombre le pongo a <b>%s</b>?", esc(p))
	kb := telegram.Keyboard{{{Text: "Sin nombre", Data: cbNoName + p}, {Text: "Cancelar", Data: cbCancel}}}
	id := a.show(ctx, msgID, text, kb)
	a.setPrompt(&prompt{rename: p, msgID: id, until: time.Now().Add(promptTTL)})
}

// addPlate adds the plate at the front of args, searches it at once and reports on one message:
// the open prompt's when there is one.
func (a *app) addPlate(ctx context.Context, args []string, promptID int64) {
	p, name, err := splitPlate(args)
	if err != nil {
		a.send(ctx, "<b>Eso no parece una matrícula española.</b>\n"+
			"Valen <code>1234ABC</code>, <code>B1234XY</code> o <code>C1234ABC</code>. Prueba otra vez.",
			cancelKeyboard)
		if promptID == 0 {
			a.setPrompt(&prompt{until: time.Now().Add(promptTTL)})
		}
		return
	}
	a.setPrompt(nil)
	v := store.Vehicle{Plate: p, Name: name}
	isNew, err := a.st.Add(v)
	if err != nil {
		a.send(ctx, "No he podido guardarla: "+esc(err.Error()), nil)
		return
	}
	if !isNew {
		a.showPanel(ctx, promptID, "Ya vigilaba "+p+"; nombre actualizado.")
		return
	}
	head := "<b>" + esc(label(v)) + "</b> añadida.\n\n"
	id := a.show(ctx, promptID, head+"Buscándola en el Tablón Edictal...", nil)
	found, err := a.check(ctx, []store.Vehicle{v}, false)
	var result string
	switch {
	case err != nil:
		result = "La primera búsqueda ha fallado; la repito en la consulta diaria."
	case found == 0:
		result = "No aparece en ningún anuncio. La busco cada día a las " + clock(a.cfg.checkAt) + "."
	default:
		result = fmt.Sprintf("Aparece en %d anuncio(s); te los he enviado justo debajo.", found)
	}
	kb := telegram.Keyboard{{{Text: "Mis matrículas", Data: cbList}, {Text: "Añadir otra", Data: cbAdd}}}
	if found > 0 {
		// The summary goes below the notices it points to.
		a.show(ctx, id, head+"Búsqueda hecha.", nil)
		a.send(ctx, head+result, kb)
		return
	}
	a.show(ctx, id, head+result, kb)
}

func (a *app) confirmDelete(ctx context.Context, msgID int64, p string) {
	st := a.st.Snapshot()
	known := false
	for _, v := range st.Vehicles {
		known = known || v.Plate == p
	}
	if !known {
		a.showPanel(ctx, msgID, p+" no estaba en la lista.")
		return
	}
	text := fmt.Sprintf("¿Dejo de vigilar <b>%s</b>?", esc(p))
	if n := len(st.Seen[p]); n > 0 {
		text += fmt.Sprintf("\nOlvidaré también los %d anuncio(s) que ya te avisé.", n)
	}
	kb := telegram.Keyboard{{{Text: "Sí, quitarla", Data: cbDeleteYes + p}, {Text: "Cancelar", Data: cbList}}}
	a.show(ctx, msgID, text, kb)
}

func (a *app) checkNow(ctx context.Context, msgID int64) {
	vehicles := a.st.Snapshot().Vehicles
	if len(vehicles) == 0 {
		a.showPanel(ctx, msgID, "")
		return
	}
	id := a.show(ctx, msgID, "Buscando en el Tablón Edictal...", nil)
	found, err := a.check(ctx, vehicles, true)
	note := "Nada nuevo."
	switch {
	case err != nil:
		note = "La búsqueda ha fallado: " + err.Error()
	case found > 0:
		note = fmt.Sprintf("%d anuncio(s) nuevo(s), arriba.", found)
		// A fresh panel below the notices instead of the old one above them.
		id = 0
	}
	a.showPanel(ctx, id, note)
}

// showPanel lists the plates with their buttons, on msgID or a new message.
func (a *app) showPanel(ctx context.Context, msgID int64, note string) {
	st := a.st.Snapshot()
	if len(st.Vehicles) == 0 {
		text := "<b>Edicto</b>\n\nTodavía no vigilo ninguna matrícula. Añade una y la busco cada día " +
			"en el Tablón Edictal Único del BOE, donde acaban las multas que no han podido entregarte."
		if note != "" {
			text = esc(note) + "\n\n" + text
		}
		a.show(ctx, msgID, text, telegram.Keyboard{{{Text: "➕ Añadir matrícula", Data: cbAdd}}})
		return
	}
	var b strings.Builder
	b.WriteString("<b>Matrículas vigiladas</b>\n")
	var kb telegram.Keyboard
	for _, v := range st.Vehicles {
		fmt.Fprintf(&b, "\n<b>%s</b>", esc(v.Plate))
		if v.Name != "" {
			fmt.Fprintf(&b, "  %s", esc(v.Name))
		}
		switch n := len(st.Seen[v.Plate]); n {
		case 0:
			b.WriteString("\nSin anuncios\n")
		case 1:
			b.WriteString("\n⚠️ 1 anuncio\n")
		default:
			fmt.Fprintf(&b, "\n⚠️ %d anuncios\n", n)
		}
		kb = append(kb, []telegram.Button{
			{Text: "✏️ " + v.Plate, Data: cbRename + v.Plate},
			{Text: "🗑 " + v.Plate, Data: cbDelete + v.Plate},
		})
	}
	kb = append(kb, []telegram.Button{{Text: "➕ Añadir", Data: cbAdd}, {Text: "🔎 Buscar ahora", Data: cbCheck}})

	b.WriteString("\n<i>")
	if st.LastCheck.IsZero() {
		b.WriteString("Aún sin consultar.")
	} else {
		b.WriteString("Última consulta " + when(st.LastCheck, time.Now()) + ".")
	}
	b.WriteString(" Busco cada día a las " + clock(a.cfg.checkAt) + ".</i>")
	if st.LastError != "" && note == "" {
		b.WriteString("\nLa última falló: " + esc(st.LastError))
	}
	if note != "" {
		b.WriteString("\n\n" + esc(note))
	}
	a.show(ctx, msgID, b.String(), kb)
}

func noticeMessage(v store.Vehicle, n teu.Notice) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ <b>%s</b> aparece en el Tablón Edictal\n", esc(label(v)))
	if n.Publisher != "" {
		b.WriteString("\n<b>" + esc(n.Publisher) + "</b>")
	}
	if n.Title != "" {
		b.WriteString("\n" + esc(n.Title))
	}
	if n.Bulletin != "" {
		b.WriteString("\n<i>" + esc(n.Bulletin) + "</i>")
	}
	b.WriteString("\n\nBusca la matrícula en el PDF: ahí están el expediente, quién la pone y el plazo " +
		"para pagar o recurrir.")
	return b.String()
}

// show edits msgID when there is one and sends a new message otherwise, returning the id used.
func (a *app) show(ctx context.Context, msgID int64, text string, kb telegram.Keyboard) int64 {
	if msgID != 0 {
		if err := a.bot.Edit(ctx, msgID, text, kb); err == nil {
			return msgID
		}
	}
	return a.send(ctx, text, kb)
}

func (a *app) send(ctx context.Context, text string, kb telegram.Keyboard) int64 {
	id, err := a.bot.Send(ctx, text, kb)
	if err != nil {
		a.log.Error("could not send the message", "err", err)
	}
	return id
}

// parseCommand splits "/edicto_alta@Bot 1234 ABC Coche" into its name and arguments.
func parseCommand(text string) (string, []string) {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return "", nil
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(fields[0], "/"), "@")
	return strings.ToLower(name), fields[1:]
}

// splitPlate takes the plate from the front of the arguments, written joined or in pieces
// ("1234 ABC", "B 1234 XY"), and leaves the rest as the vehicle's name.
func splitPlate(args []string) (string, string, error) {
	for n := min(len(args), 3); n >= 1; n-- {
		if p, err := plate.Normalize(strings.Join(args[:n], "")); err == nil {
			return p, strings.Join(args[n:], " "), nil
		}
	}
	if len(args) == 0 {
		return "", "", errors.New("falta la matrícula")
	}
	_, err := plate.Normalize(args[0])
	return "", "", err
}

func label(v store.Vehicle) string {
	if v.Name == "" {
		return v.Plate
	}
	return v.Plate + " (" + v.Name + ")"
}

func esc(s string) string { return html.EscapeString(s) }

func clock(d time.Duration) string {
	return fmt.Sprintf("%02d:%02d", int(d.Hours()), int(d.Minutes())%60)
}

// when reads a past time the way a person would: "hoy a las 09:00", "ayer a las 09:00", "el 02/01".
func when(t, now time.Time) string {
	t = t.In(now.Location())
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(today):
		return "hoy a las " + t.Format("15:04")
	case !t.Before(today.AddDate(0, 0, -1)):
		return "ayer a las " + t.Format("15:04")
	default:
		return "el " + t.Format("02/01")
	}
}
