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
	cbAddPlate  = "edicto_add_plate"
	cbAddPerson = "edicto_add_person"
	cbAddCase   = "edicto_add_case"
	cbCheck     = "edicto_check"
	cbCheckOne  = "edicto_chk:"
	cbCancel    = "edicto_cancel"
	cbRename    = "edicto_ren:"
	cbNoName    = "edicto_noname:"
	cbDelete    = "edicto_del:"
	cbDeleteYes = "edicto_delok:"

	promptTTL  = 10 * time.Minute
	maxNameLen = 60
)

// prompt is the question the bot is waiting a typed answer for. Plain text reaches edicto as
// switchboard's fallback, and is ignored unless a prompt is open.
type prompt struct {
	kind   ident.Kind // what is being added; empty takes a plate or a DNI/NIE
	rename string     // the id being renamed instead
	msgID  int64
	until  time.Time
}

type command struct {
	Name        string `json:"command"`
	Description string `json:"description"`
}

var commands = []command{
	{"edicto_lista", "Multas: matrículas, personas y expedientes vigilados"},
	{"edicto_alta", "Multas: vigilar una matrícula, un DNI/NIE o un expediente"},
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
		kind, rest := kindFromArgs(args)
		if len(rest) == 0 {
			if kind == "" {
				a.askKind(ctx, 0)
			} else {
				a.askEntry(ctx, 0, kind)
			}
			return
		}
		a.add(ctx, msgID, kind, rest, 0)
	case "edicto_baja":
		a.forget(ctx, msgID, args)
		kind, rest := kindFromArgs(args)
		w, err := parseEntry(kind, rest, false)
		if err != nil {
			a.showPanel(ctx, 0, "")
			return
		}
		a.confirmDelete(ctx, 0, w.ID)
	case "edicto_buscar":
		a.checkNow(ctx, 0)
	}
}

// kindFromArgs reads "/edicto_alta expediente 2026/123": a file number needs saying, as it has
// no shape of its own.
func kindFromArgs(args []string) (ident.Kind, []string) {
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "exp", "expediente":
			return ident.Case, args[1:]
		}
	}
	return "", args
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
		a.askKind(ctx, msgID)
	case data == cbAddPlate:
		a.askEntry(ctx, msgID, ident.Plate)
	case data == cbAddPerson:
		a.askEntry(ctx, msgID, ident.Person)
	case data == cbAddCase:
		a.askEntry(ctx, msgID, ident.Case)
	case data == cbCheck:
		toast = "Buscando..."
		go a.checkNow(ctx, msgID)
	case strings.HasPrefix(data, cbCheckOne):
		if w, ok := byRef(cbCheckOne); ok {
			toast = "Buscando..."
			go a.checkOne(ctx, msgID, w)
		}
	case strings.HasPrefix(data, cbRename):
		if w, ok := byRef(cbRename); ok {
			a.askName(ctx, msgID, w)
		}
	case strings.HasPrefix(data, cbNoName):
		a.setPrompt(nil)
		if w, ok := byRef(cbNoName); ok && w.Kind != ident.Person {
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
		a.add(ctx, msgID, pr.kind, strings.Fields(text), pr.msgID)
		return
	}
	var w store.Watch
	for _, x := range a.st.Snapshot().Watches {
		if x.ID == pr.rename {
			w = x
		}
	}
	if w.ID == "" {
		a.setPrompt(nil)
		a.showPanel(ctx, pr.msgID, "Ya no está en la lista.")
		return
	}
	name, err := cleanName(w.Kind, strings.Fields(text))
	if err != nil {
		a.send(ctx, "<b>"+esc(capitalize(err.Error()))+".</b>\nPrueba otra vez.", cancelKeyboard)
		return
	}
	a.setPrompt(nil)
	w.Name = name
	if _, err := a.st.Add(w); err != nil {
		a.send(ctx, "No he podido guardar el nombre: "+esc(err.Error()), nil)
		return
	}
	if err := a.bot.Delete(ctx, pr.msgID); err != nil {
		a.log.Warn("could not delete the question", "err", err)
	}
	a.send(ctx, "✅ Guardado: <b>"+esc(display(w))+"</b>", telegram.Keyboard{{{Text: "Ver la lista", Data: cbList}}})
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

func (a *app) askKind(ctx context.Context, msgID int64) {
	a.setPrompt(nil)
	kb := telegram.Keyboard{
		{{Text: "🚗 Vehículo", Data: cbAddPlate}, {Text: "👤 Persona", Data: cbAddPerson}, {Text: "📄 Expediente", Data: cbAddCase}},
		{{Text: "Cancelar", Data: cbCancel}},
	}
	a.show(ctx, msgID, "<b>¿Qué quieres vigilar?</b>", kb)
}

func (a *app) askEntry(ctx context.Context, msgID int64, kind ident.Kind) {
	var text string
	switch kind {
	case ident.Plate:
		text = "<b>Nuevo vehículo</b>\n\nEscribe la matrícula y, si quieres, un nombre.\n" +
			"Por ejemplo: <code>1234ABC Coche</code>"
	case ident.Person:
		text = "<b>Nueva persona</b>\n\nEscribe el DNI/NIE, el nombre y los apellidos.\n" +
			"Por ejemplo: <code>12345678Z Ana Pérez Gil</code>\n\n" +
			"<i>Lo busco también por nombre, por si un anuncio tapa el DNI. Borro tu mensaje del chat, " +
			"lo guardo cifrado y en los mensajes saldrá así: *****678Z Ana P.G.</i>"
	case ident.Case:
		text = "<b>Nuevo expediente</b>\n\nEscribe el número de expediente tal como sale en la multa y, " +
			"si quieres, un nombre.\nPor ejemplo: <code>2026SACH1234567 Radar Ronda del Mig</code>\n\n" +
			"<i>Sirve para seguir una multa que ya tienes: resolución, apremio, embargo.</i>"
	}
	id := a.show(ctx, msgID, text, cancelKeyboard)
	a.setPrompt(&prompt{kind: kind, msgID: id, until: time.Now().Add(promptTTL)})
}

func (a *app) askName(ctx context.Context, msgID int64, w store.Watch) {
	shown := ident.Masked(w.Kind, w.ID)
	text := fmt.Sprintf("¿Qué nombre le pongo a <b>%s</b>?", esc(shown))
	kb := telegram.Keyboard{{{Text: "Sin nombre", Data: cbNoName + a.st.Ref(w.ID)}, {Text: "Cancelar", Data: cbCancel}}}
	if w.Kind == ident.Person {
		text = fmt.Sprintf("Escribe el nombre y los apellidos de <b>%s</b>.\nPor ejemplo: <code>Ana Pérez Gil</code>",
			esc(shown))
		kb = cancelKeyboard
	}
	id := a.show(ctx, msgID, text, kb)
	a.setPrompt(&prompt{rename: w.ID, msgID: id, until: time.Now().Add(promptTTL)})
}

// parseEntry reads what is being added: kind is empty for a plate or a DNI/NIE told apart by
// shape. A person needs a full name, which is how they are searched for when a notice hides the
// DNI; requireName is false only to find an existing entry.
func parseEntry(kind ident.Kind, args []string, requireName bool) (store.Watch, error) {
	if kind == ident.Case {
		if len(args) == 0 {
			return store.Watch{}, errors.New("falta el número de expediente")
		}
		id, err := ident.ParseCase(args[0])
		if err != nil {
			return store.Watch{}, err
		}
		name, _ := cleanName(ident.Case, args[1:])
		return store.Watch{Kind: ident.Case, ID: id, Name: name}, nil
	}
	got, id, rest, err := splitID(args)
	if err != nil {
		return store.Watch{}, err
	}
	switch {
	case kind == ident.Plate && got == ident.Person:
		return store.Watch{}, errors.New("eso es un DNI/NIE, no una matrícula")
	case kind == ident.Person && got == ident.Plate:
		return store.Watch{}, errors.New("eso es una matrícula, no un DNI/NIE")
	}
	w := store.Watch{Kind: got, ID: id}
	if !requireName {
		return w, nil
	}
	w.Name, err = cleanName(got, strings.Fields(rest))
	return w, err
}

// cleanName joins a name's words; a person's must be a full name.
func cleanName(kind ident.Kind, words []string) (string, error) {
	name := strings.Join(words, " ")
	if len([]rune(name)) > maxNameLen {
		name = string([]rune(name)[:maxNameLen])
	}
	if kind != ident.Person {
		return name, nil
	}
	n, err := ident.ParseName(name)
	if err != nil {
		return "", fmt.Errorf("%w, como en Ana Pérez Gil", err)
	}
	return n.String(), nil
}

// add watches what args hold, searches it at once and confirms at the bottom of the chat.
func (a *app) add(ctx context.Context, msgID int64, kind ident.Kind, args []string, promptID int64) {
	w, err := parseEntry(kind, args, true)
	erased := a.forget(ctx, msgID, args)
	if err != nil {
		text := "<b>" + esc(capitalize(err.Error())) + ".</b>\nPrueba otra vez."
		if erased {
			text += "\n\n" + erasedNote
		}
		a.send(ctx, text, cancelKeyboard)
		if promptID == 0 {
			a.setPrompt(&prompt{kind: kind, until: time.Now().Add(promptTTL)})
		}
		return
	}
	a.setPrompt(nil)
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
	if msgID == 0 || !personLike.MatchString(strings.NewReplacer(".", "", "-", "").Replace(strings.Join(args, " "))) {
		return false
	}
	if err := a.bot.Delete(ctx, msgID); err != nil {
		a.log.Warn("could not delete the message with a DNI", "err", err)
		return false
	}
	return true
}

// A word of seven or eight digits, with or without its letters, is a DNI/NIE, valid or not.
// Plates have four digits, and file numbers glue theirs to letters or a slash.
var personLike = regexp.MustCompile(`(^|[^0-9A-Za-z/])[XYZxyz]?[0-9]{7,8} ?[A-Za-z]?([^0-9A-Za-z/]|$)`)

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

// checkOne searches a single watch from its row; it is not the daily check, so the panel's
// last-check time stays.
func (a *app) checkOne(ctx context.Context, msgID int64, w store.Watch) {
	id := a.show(ctx, msgID, "Buscando <b>"+esc(display(w))+"</b> en el Tablón Edictal...", nil)
	found, err := a.check(ctx, []store.Watch{w}, false)
	note := display(w) + ": nada nuevo."
	switch {
	case err != nil:
		note = display(w) + ": la búsqueda ha fallado."
	case found > 0:
		note = fmt.Sprintf("%s: %d anuncio(s) nuevo(s), arriba.", display(w), found)
		id = 0
	}
	a.showPanel(ctx, id, note)
}

// showPanel lists what is watched by kind, with its buttons, on msgID or a new message.
func (a *app) showPanel(ctx context.Context, msgID int64, note string) {
	st := a.st.Snapshot()
	if len(st.Watches) == 0 {
		text := "<b>Edicto</b>\n\nTodavía no vigilo nada. Dame una matrícula, un DNI/NIE o un expediente " +
			"y lo busco cada día en el Tablón Edictal Único del BOE, donde acaban las multas que no han " +
			"podido entregarte."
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
	}{{ident.Plate, "Vehículos"}, {ident.Person, "Personas"}, {ident.Case, "Expedientes"}} {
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
			if name := shortName(w); name != "" {
				fmt.Fprintf(&b, "  %s", esc(name))
			}
			if w.Kind == ident.Person {
				if _, err := ident.ParseName(w.Name); err != nil {
					b.WriteString("\nFaltan nombre y apellidos: solo lo busco por DNI. Toca ✏️ para añadirlos.")
				}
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
			if name := shortName(w); name != "" {
				label = name
			}
			ref := a.st.Ref(w.ID)
			kb = append(kb, []telegram.Button{
				{Text: "🔎 " + label, Data: cbCheckOne + ref},
				{Text: "✏️", Data: cbRename + ref},
				{Text: "🗑", Data: cbDelete + ref},
			})
		}
	}
	bottom := []telegram.Button{{Text: "➕ Añadir", Data: cbAdd}}
	if len(st.Watches) > 1 {
		bottom = append(bottom, telegram.Button{Text: "🔎 Buscar todo", Data: cbCheck})
	}
	kb = append(kb, bottom)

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

func noticeMessage(w store.Watch, n teu.Notice, byName bool) string {
	var b strings.Builder
	if byName {
		fmt.Fprintf(&b, "🔎 <b>Posible coincidencia por nombre: %s</b>\n", esc(display(w)))
	} else {
		fmt.Fprintf(&b, "⚠️ <b>%s</b> aparece en el Tablón Edictal\n", esc(display(w)))
	}
	if n.Publisher != "" {
		b.WriteString("\n<b>" + esc(n.Publisher) + "</b>")
	}
	if n.Title != "" {
		b.WriteString("\n" + esc(n.Title))
	}
	if n.Bulletin != "" {
		b.WriteString("\n<i>" + esc(n.Bulletin) + "</i>")
	}
	switch {
	case byName:
		b.WriteString("\n\nEl anuncio nombra a alguien con ese nombre, pero no con su DNI. Comprueba en el PDF " +
			"que es esta persona antes de nada.")
	default:
		what := map[ident.Kind]string{ident.Plate: "la matrícula", ident.Person: "el DNI/NIE", ident.Case: "el expediente"}[w.Kind]
		b.WriteString("\n\nBusca " + what + " en el PDF: ahí están el expediente, quién lo emite y el plazo " +
			"para pagar o recurrir.")
	}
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

// shortName is a watch's name as shown: a person's given name and surname initials.
func shortName(w store.Watch) string {
	if w.Kind == ident.Person {
		if n, err := ident.ParseName(w.Name); err == nil {
			return n.Short()
		}
	}
	return w.Name
}

// display is a watch as shown anywhere: "*****123M Juan P.G.", "0179MYP XSR".
func display(w store.Watch) string {
	shown := ident.Masked(w.Kind, w.ID)
	if name := shortName(w); name != "" {
		return shown + " " + name
	}
	return shown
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
