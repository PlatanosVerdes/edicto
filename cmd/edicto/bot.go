package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/PlatanosVerdes/edicto/internal/ident"
	"github.com/PlatanosVerdes/edicto/internal/store"
	"github.com/PlatanosVerdes/edicto/internal/telegram"
	"github.com/PlatanosVerdes/edicto/internal/teu"
)

// Button data carries the edicto_ prefix, so switchboard routes the presses here, and a watch's
// keyed ref instead of its id, so no DNI is stored with Telegram.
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
	rename string // the id being renamed; empty when adding one
	msgID  int64
	until  time.Time
}

type command struct {
	Name        string `json:"command"`
	Description string `json:"description"`
}

var commands = []command{
	{"edicto_lista", "Multas: matrículas y personas vigiladas"},
	{"edicto_alta", "Multas: vigilar una matrícula o un DNI/NIE"},
	{"edicto_buscar", "Multas: buscar ahora en el Tablón Edictal"},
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
		go a.onMessage(ctx, u.Message.MessageID, u.Message.Text)
	case u.Callback != nil && u.Callback.Message != nil && u.Callback.Message.Chat.ID == a.cfg.chat:
		go a.onButton(ctx, u.Callback.ID, u.Callback.Data, u.Callback.Message.MessageID)
	}
}

func (a *app) onMessage(ctx context.Context, msgID int64, text string) {
	name, args := parseCommand(text)
	if name == "" {
		a.onAnswer(ctx, msgID, text)
		return
	}
	a.setPrompt(nil)
	switch name {
	case "edicto", "edicto_lista", "edicto_start":
		a.showPanel(ctx, 0, "")
	case "edicto_alta":
		if len(args) == 0 {
			a.askID(ctx, 0)
		} else {
			a.add(ctx, msgID, args, 0)
		}
	case "edicto_baja":
		_, id, _, err := splitID(args)
		a.forget(ctx, msgID, args)
		if err != nil {
			a.showPanel(ctx, 0, "")
			return
		}
		a.confirmDelete(ctx, 0, id)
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
	byRef := func(prefix string) (store.Watch, bool) {
		w, ok := a.st.ByRef(strings.TrimPrefix(data, prefix))
		if !ok {
			toast = "Ya no está en la lista"
			a.showPanel(ctx, msgID, "")
		}
		return w, ok
	}
	switch {
	case data == cbList, data == cbCancel:
		a.setPrompt(nil)
		a.showPanel(ctx, msgID, "")
	case data == cbAdd:
		a.askID(ctx, msgID)
	case data == cbCheck:
		toast = "Buscando..."
		go a.checkNow(ctx, msgID)
	case strings.HasPrefix(data, cbRename):
		if w, ok := byRef(cbRename); ok {
			a.askName(ctx, msgID, w)
		}
	case strings.HasPrefix(data, cbNoName):
		a.setPrompt(nil)
		if w, ok := byRef(cbNoName); ok {
			w.Name = ""
			if _, err := a.st.Add(w); err != nil {
				toast = "No he podido guardarlo"
				return
			}
			a.showPanel(ctx, msgID, "Nombre quitado.")
		}
	case strings.HasPrefix(data, cbDeleteYes):
		if w, ok := byRef(cbDeleteYes); ok {
			if _, err := a.st.Remove(w.ID); err != nil {
				toast = "No he podido quitarlo"
				return
			}
			toast = "Quitado"
			a.showPanel(ctx, msgID, "Ya no vigilo "+display(w)+".")
		}
	case strings.HasPrefix(data, cbDelete):
		if w, ok := byRef(cbDelete); ok {
			a.confirmDelete(ctx, msgID, w.ID)
		}
	}
}

// onAnswer takes typed text as the answer to the open prompt.
func (a *app) onAnswer(ctx context.Context, msgID int64, text string) {
	pr := a.currentPrompt()
	if pr == nil {
		return
	}
	if pr.rename == "" {
		a.add(ctx, msgID, strings.Fields(text), pr.msgID)
		return
	}
	name := strings.Join(strings.Fields(text), " ")
	if len([]rune(name)) > maxNameLen {
		name = string([]rune(name)[:maxNameLen])
	}
	a.setPrompt(nil)
	for _, w := range a.st.Snapshot().Watches {
		if w.ID == pr.rename {
			w.Name = name
			if _, err := a.st.Add(w); err != nil {
				a.send(ctx, "No he podido guardar el nombre: "+esc(err.Error()), nil)
				return
			}
		}
	}
	a.showPanel(ctx, pr.msgID, "Nombre guardado.")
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

func (a *app) askID(ctx context.Context, msgID int64) {
	text := "<b>Vigilar algo nuevo</b>\n\nEscríbeme una matrícula o un DNI/NIE y, si quieres, un nombre detrás.\n" +
		"Por ejemplo: <code>1234ABC Coche</code> o <code>12345678Z Ana</code>\n\n" +
		"<i>Si es un DNI/NIE, borro tu mensaje del chat y lo guardo cifrado.</i>"
	id := a.show(ctx, msgID, text, cancelKeyboard)
	a.setPrompt(&prompt{msgID: id, until: time.Now().Add(promptTTL)})
}

func (a *app) askName(ctx context.Context, msgID int64, w store.Watch) {
	text := fmt.Sprintf("¿Qué nombre le pongo a <b>%s</b>?", esc(ident.Masked(w.Kind, w.ID)))
	kb := telegram.Keyboard{{{Text: "Sin nombre", Data: cbNoName + a.st.Ref(w.ID)}, {Text: "Cancelar", Data: cbCancel}}}
	id := a.show(ctx, msgID, text, kb)
	a.setPrompt(&prompt{rename: w.ID, msgID: id, until: time.Now().Add(promptTTL)})
}

// add watches the id at the front of args, searches it at once and reports on one message: the
// open prompt's when there is one.
func (a *app) add(ctx context.Context, msgID int64, args []string, promptID int64) {
	kind, id, name, err := splitID(args)
	erased := a.forget(ctx, msgID, args)
	if err != nil {
		text := "<b>" + esc(capitalize(err.Error())) + ".</b>\nPrueba otra vez."
		if erased {
			text += "\n\n" + erasedNote
		}
		a.send(ctx, text, cancelKeyboard)
		if promptID == 0 {
			a.setPrompt(&prompt{until: time.Now().Add(promptTTL)})
		}
		return
	}
	a.setPrompt(nil)
	w := store.Watch{Kind: kind, ID: id, Name: name}
	isNew, err := a.st.Add(w)
	if err != nil {
		a.send(ctx, "No he podido guardarlo: "+esc(err.Error()), nil)
		return
	}
	// The question is answered: drop it, and confirm at the bottom where the answer was typed.
	if promptID != 0 {
		if err := a.bot.Delete(ctx, promptID); err != nil {
			a.log.Warn("could not delete the question", "err", err)
		}
	}
	verb := "Guardado"
	if !isNew {
		verb = "Ya lo vigilaba, nombre actualizado"
	}
	head := "✅ " + verb + ": <b>" + esc(display(w)) + "</b>"
	if erased {
		head += "\n" + erasedNote
	}
	kb := telegram.Keyboard{{{Text: "Ver la lista", Data: cbList}, {Text: "Añadir otro", Data: cbAdd}}}
	if !isNew {
		a.send(ctx, head, kb)
		return
	}
	head += "\n\n"
	shown := a.send(ctx, head+"Buscando en el Tablón Edictal...", nil)
	found, err := a.check(ctx, []store.Watch{w}, false)
	var result string
	switch {
	case err != nil:
		result = "La primera búsqueda ha fallado; la repito en la consulta diaria."
	case found == 0:
		result = "No aparece en ningún anuncio. Lo busco cada día a las " + clock(a.cfg.checkAt) + "."
	default:
		result = fmt.Sprintf("Aparece en %d anuncio(s); te los he enviado justo debajo.", found)
	}
	if found > 0 {
		// The summary goes below the notices it points to.
		a.show(ctx, shown, head+"Búsqueda hecha.", nil)
		a.send(ctx, head+result, kb)
		return
	}
	a.show(ctx, shown, head+result, kb)
}

const erasedNote = "<i>He borrado tu mensaje para que el DNI/NIE no quede en el chat.</i>"

// forget deletes the owner's message when it looks like it carries a DNI/NIE, valid or not, so
// the chat does not keep it. It reports whether it did.
func (a *app) forget(ctx context.Context, msgID int64, args []string) bool {
	if msgID == 0 || !personLike.MatchString(strings.NewReplacer(".", "", "-", "").Replace(strings.Join(args, ""))) {
		return false
	}
	if err := a.bot.Delete(ctx, msgID); err != nil {
		a.log.Warn("could not delete the message with a DNI", "err", err)
		return false
	}
	return true
}

// A plate has four digits; seven or eight in a row are a DNI/NIE.
var personLike = regexp.MustCompile(`[0-9]{7,8}`)

func (a *app) confirmDelete(ctx context.Context, msgID int64, id string) {
	st := a.st.Snapshot()
	var w store.Watch
	for _, x := range st.Watches {
		if x.ID == id {
			w = x
		}
	}
	if w.ID == "" {
		a.showPanel(ctx, msgID, "No estaba en la lista.")
		return
	}
	text := fmt.Sprintf("¿Dejo de vigilar <b>%s</b>?", esc(display(w)))
	if n := len(st.Seen[id]); n > 0 {
		text += fmt.Sprintf("\nOlvidaré también los %d anuncio(s) que ya te avisé.", n)
	}
	kb := telegram.Keyboard{{{Text: "Sí, quitarlo", Data: cbDeleteYes + a.st.Ref(id)}, {Text: "Cancelar", Data: cbList}}}
	a.show(ctx, msgID, text, kb)
}

func (a *app) checkNow(ctx context.Context, msgID int64) {
	watches := a.st.Snapshot().Watches
	if len(watches) == 0 {
		a.showPanel(ctx, msgID, "")
		return
	}
	id := a.show(ctx, msgID, "Buscando en el Tablón Edictal...", nil)
	found, err := a.check(ctx, watches, true)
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

// showPanel lists what is watched, plates first, with their buttons, on msgID or a new message.
func (a *app) showPanel(ctx context.Context, msgID int64, note string) {
	st := a.st.Snapshot()
	if len(st.Watches) == 0 {
		text := "<b>Edicto</b>\n\nTodavía no vigilo nada. Dame una matrícula o un DNI/NIE y lo busco cada día " +
			"en el Tablón Edictal Único del BOE, donde acaban las multas que no han podido entregarte."
		if note != "" {
			text = esc(note) + "\n\n" + text
		}
		a.show(ctx, msgID, text, telegram.Keyboard{{{Text: "➕ Añadir", Data: cbAdd}}})
		return
	}
	var b strings.Builder
	var kb telegram.Keyboard
	for _, section := range []struct {
		kind  ident.Kind
		title string
	}{{ident.Plate, "Vehículos"}, {ident.Person, "Personas"}} {
		first := true
		for _, w := range st.Watches {
			if w.Kind != section.kind {
				continue
			}
			if first {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString("<b>" + section.title + "</b>\n")
				first = false
			}
			shown := ident.Masked(w.Kind, w.ID)
			fmt.Fprintf(&b, "\n<code>%s</code>", esc(shown))
			if w.Name != "" {
				fmt.Fprintf(&b, "  %s", esc(w.Name))
			}
			switch n := len(st.Seen[w.ID]); n {
			case 0:
				b.WriteString("\nSin anuncios\n")
			case 1:
				b.WriteString("\n⚠️ 1 anuncio\n")
			default:
				fmt.Fprintf(&b, "\n⚠️ %d anuncios\n", n)
			}
			label := shown
			if w.Name != "" {
				label = w.Name
			}
			ref := a.st.Ref(w.ID)
			kb = append(kb, []telegram.Button{
				{Text: "✏️ " + label, Data: cbRename + ref},
				{Text: "🗑 " + label, Data: cbDelete + ref},
			})
		}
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

func noticeMessage(w store.Watch, n teu.Notice) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ <b>%s</b> aparece en el Tablón Edictal\n", esc(display(w)))
	if n.Publisher != "" {
		b.WriteString("\n<b>" + esc(n.Publisher) + "</b>")
	}
	if n.Title != "" {
		b.WriteString("\n" + esc(n.Title))
	}
	if n.Bulletin != "" {
		b.WriteString("\n<i>" + esc(n.Bulletin) + "</i>")
	}
	what := "la matrícula"
	if w.Kind == ident.Person {
		what = "el DNI/NIE"
	}
	b.WriteString("\n\nBusca " + what + " en el PDF: ahí están el expediente, quién lo emite y el plazo " +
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

// splitID takes a plate or DNI/NIE from the front of the arguments, written joined or in pieces
// ("1234 ABC", "B 1234 XY", "12345678 Z"), and leaves the rest as the name.
func splitID(args []string) (ident.Kind, string, string, error) {
	var firstErr error
	for n := min(len(args), 4); n >= 1; n-- {
		kind, id, err := ident.Parse(strings.Join(args[:n], ""))
		if err == nil {
			return kind, id, strings.Join(args[n:], " "), nil
		}
		// A DNI with a wrong letter says so, rather than "not an id".
		if errors.Is(err, ident.ErrControlDigit) || firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("falta la matrícula o el DNI/NIE")
	}
	return "", "", "", firstErr
}

// display is a watch as shown anywhere: the DNI/NIE masked, the name when there is one.
func display(w store.Watch) string {
	shown := ident.Masked(w.Kind, w.ID)
	if w.Name == "" {
		return shown
	}
	return w.Name + " (" + shown + ")"
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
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
